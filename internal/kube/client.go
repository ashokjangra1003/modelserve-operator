// Package kube is a minimal Kubernetes REST client built on net/http.
//
// It supports exactly what the operator needs: get, list, create, update,
// update of the status subresource, and streaming watches.
package kube

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ErrNotFound is returned when the API server answers 404.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned on 409: the object changed since it was read
// (optimistic concurrency) or it already exists.
var ErrConflict = errors.New("conflict")

// ErrGone is returned on 410: the watch's resourceVersion is too old,
// so the caller must list again.
var ErrGone = errors.New("resource version too old")

type Client struct {
	Base  string // e.g. https://10.0.0.1:443 or http://127.0.0.1:8001
	Token string
	HTTP  *http.Client
}

// InCluster builds a client from the service-account files every pod gets.
func InCluster() (*Client, error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("not running in a cluster (KUBERNETES_SERVICE_HOST is empty)")
	}
	const dir = "/var/run/secrets/kubernetes.io/serviceaccount/"
	token, err := os.ReadFile(dir + "token")
	if err != nil {
		return nil, err
	}
	ca, err := os.ReadFile(dir + "ca.crt")
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("could not parse service-account CA")
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	return &Client{
		Base:  "https://" + host + ":" + port,
		Token: strings.TrimSpace(string(token)),
		HTTP:  &http.Client{Transport: tr},
	}, nil
}

// New builds a client for a plain URL, for example `kubectl proxy`
// (http://127.0.0.1:8001), which handles authentication itself.
func New(base string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{}}
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := c.HTTP.Do(req.WithContext(ctx))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := statusError(resp); err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func statusError(resp *http.Response) error {
	switch {
	case resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode == http.StatusConflict:
		return ErrConflict
	case resp.StatusCode == http.StatusGone:
		return ErrGone
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
}

func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

func (c *Client) Create(ctx context.Context, collectionPath string, obj, out any) error {
	return c.do(ctx, http.MethodPost, collectionPath, obj, out)
}

// Update replaces an object. The object must carry the resourceVersion that
// was read; the API server rejects the write with 409 if it changed since.
func (c *Client) Update(ctx context.Context, path string, obj, out any) error {
	return c.do(ctx, http.MethodPut, path, obj, out)
}

// Watch streams events for a collection starting after resourceVersion and
// calls fn for each raw event line until ctx ends, the server closes the
// stream, or fn returns an error.
func (c *Client) Watch(ctx context.Context, collectionPath, resourceVersion string, fn func(line []byte) error) error {
	sep := "?"
	if strings.Contains(collectionPath, "?") {
		sep = "&"
	}
	url := c.Base + collectionPath + sep + "watch=1&allowWatchBookmarks=true&timeoutSeconds=300&resourceVersion=" + resourceVersion
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := statusError(resp); err != nil {
		return fmt.Errorf("watch %s: %w", collectionPath, err)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if err := fn(line); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return sc.Err()
}
