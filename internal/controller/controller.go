// Package controller reconciles ModelServer resources: for each one it keeps
// a Deployment of model-serving pods and a Service in front of them, and
// reports progress back in the ModelServer's status.
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ashokjangra1003/modelserve-operator/api"
	"github.com/ashokjangra1003/modelserve-operator/internal/kube"
	"github.com/ashokjangra1003/modelserve-operator/internal/queue"
)

type Controller struct {
	Kube      *kube.Client
	Queue     *queue.Queue
	Namespace string // "" watches all namespaces
	Log       *slog.Logger
	// Resync re-queues every ModelServer this often, as a safety net.
	Resync time.Duration
}

func New(c *kube.Client, namespace string, log *slog.Logger) *Controller {
	return &Controller{Kube: c, Queue: queue.New(), Namespace: namespace, Log: log, Resync: 5 * time.Minute}
}

// ---------- paths ----------

func msCollection(ns string) string {
	if ns == "" {
		return "/apis/" + api.Group + "/" + api.Version + "/" + api.Plural
	}
	return "/apis/" + api.Group + "/" + api.Version + "/namespaces/" + ns + "/" + api.Plural
}
func msPath(ns, name string) string { return msCollection(ns) + "/" + name }
func deployCollection(ns string) string {
	if ns == "" {
		return "/apis/apps/v1/deployments"
	}
	return "/apis/apps/v1/namespaces/" + ns + "/deployments"
}
func svcCollection(ns string) string { return "/api/v1/namespaces/" + ns + "/services" }

func key(ns, name string) string { return ns + "/" + name }
func splitKey(k string) (ns, name string) {
	ns, name, _ = strings.Cut(k, "/")
	return
}

// ---------- reconcile ----------

// Reconcile makes the cluster match one ModelServer's spec. It is idempotent:
// running it again when nothing changed makes no writes.
func (c *Controller) Reconcile(ctx context.Context, k string) error {
	ns, name := splitKey(k)
	var ms api.ModelServer
	if err := c.Kube.Get(ctx, msPath(ns, name), &ms); err != nil {
		if errors.Is(err, kube.ErrNotFound) {
			// Deleted. Owner references let Kubernetes remove the children.
			return nil
		}
		return err
	}
	if ms.Metadata.DeletionTimestamp != nil {
		return nil
	}
	if err := validate(&ms); err != nil {
		return c.setStatus(ctx, &ms, api.ModelServerStatus{Phase: "Degraded", Message: err.Error()})
	}

	dep, err := c.ensureDeployment(ctx, &ms)
	if err != nil {
		return fmt.Errorf("deployment: %w", err)
	}
	if err := c.ensureService(ctx, &ms); err != nil {
		return fmt.Errorf("service: %w", err)
	}

	want := replicasOf(&ms)
	st := api.ModelServerStatus{
		ReadyReplicas:      dep.Status.ReadyReplicas,
		URL:                fmt.Sprintf("http://%s.%s.svc/predict", childName(&ms), ns),
		ObservedGeneration: ms.Metadata.Generation,
	}
	switch {
	case dep.Status.ReadyReplicas >= want && want > 0:
		st.Phase, st.Message = "Ready", fmt.Sprintf("%d/%d replicas ready", dep.Status.ReadyReplicas, want)
	default:
		st.Phase, st.Message = "Pending", fmt.Sprintf("%d/%d replicas ready", dep.Status.ReadyReplicas, want)
	}
	return c.setStatus(ctx, &ms, st)
}

func validate(ms *api.ModelServer) error {
	switch {
	case ms.Spec.Image == "":
		return errors.New("spec.image is required")
	case ms.Spec.ModelName == "":
		return errors.New("spec.modelName is required")
	case ms.Spec.Replicas != nil && *ms.Spec.Replicas < 0:
		return errors.New("spec.replicas must be 0 or more")
	case ms.Spec.Port < 0 || ms.Spec.Port > 65535:
		return errors.New("spec.port must be between 1 and 65535")
	}
	return nil
}

func (c *Controller) ensureDeployment(ctx context.Context, ms *api.ModelServer) (*api.Deployment, error) {
	want := desiredDeployment(ms)
	path := deployCollection(ms.Metadata.Namespace) + "/" + want.Metadata.Name
	var have api.Deployment
	err := c.Kube.Get(ctx, path, &have)
	if errors.Is(err, kube.ErrNotFound) {
		var created api.Deployment
		if err := c.Kube.Create(ctx, deployCollection(ms.Metadata.Namespace), want, &created); err != nil {
			return nil, err
		}
		c.Log.Info("created deployment", "modelserver", ms.Metadata.Name, "deployment", want.Metadata.Name)
		return &created, nil
	}
	if err != nil {
		return nil, err
	}
	if !ownedBy(have.Metadata, ms) {
		return nil, fmt.Errorf("deployment %s exists and is not owned by this ModelServer", want.Metadata.Name)
	}
	if !deploymentDrift(&have, &want) {
		return &have, nil
	}
	// Keep what the API server owns, replace what we own.
	have.Spec.Replicas = want.Spec.Replicas
	have.Spec.Template = want.Spec.Template
	have.Metadata.Labels = want.Metadata.Labels
	var updated api.Deployment
	if err := c.Kube.Update(ctx, path, have, &updated); err != nil {
		return nil, err // 409 means someone else wrote first: retry with backoff
	}
	c.Log.Info("updated deployment", "modelserver", ms.Metadata.Name, "replicas", *want.Spec.Replicas, "image", ms.Spec.Image)
	return &updated, nil
}

func (c *Controller) ensureService(ctx context.Context, ms *api.ModelServer) error {
	want := desiredService(ms)
	path := svcCollection(ms.Metadata.Namespace) + "/" + want.Metadata.Name
	var have api.Service
	err := c.Kube.Get(ctx, path, &have)
	if errors.Is(err, kube.ErrNotFound) {
		if err := c.Kube.Create(ctx, svcCollection(ms.Metadata.Namespace), want, nil); err != nil {
			return err
		}
		c.Log.Info("created service", "modelserver", ms.Metadata.Name, "service", want.Metadata.Name)
		return nil
	}
	if err != nil {
		return err
	}
	if !ownedBy(have.Metadata, ms) {
		return fmt.Errorf("service %s exists and is not owned by this ModelServer", want.Metadata.Name)
	}
	if !serviceDrift(&have, &want) {
		return nil
	}
	have.Spec.Ports, have.Spec.Selector = want.Spec.Ports, want.Spec.Selector
	return c.Kube.Update(ctx, path, have, nil)
}

// setStatus writes the status subresource only when it changed, so a
// reconcile with nothing to do makes no API writes.
func (c *Controller) setStatus(ctx context.Context, ms *api.ModelServer, st api.ModelServerStatus) error {
	if ms.Status == st {
		return nil
	}
	ms.Status = st
	return c.Kube.Update(ctx, msPath(ms.Metadata.Namespace, ms.Metadata.Name)+"/status", ms, nil)
}

// ---------- informers and workers ----------

// Run lists and watches ModelServers and their Deployments, and runs
// `workers` goroutines that reconcile keys from the queue. It blocks until
// ctx is cancelled.
func (c *Controller) Run(ctx context.Context, workers int) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		c.informer(ctx, "modelservers", msCollection(c.Namespace), c.onModelServerEvent)
	}()
	go func() {
		defer wg.Done()
		c.informer(ctx, "deployments", deployCollection(c.Namespace)+"?labelSelector="+api.ManagedByLabel+"%3D"+api.ManagedByValue, c.onDeploymentEvent)
	}()
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c.worker(ctx) }()
	}
	go func() { <-ctx.Done(); c.Queue.ShutDown() }()
	wg.Wait()
}

func (c *Controller) worker(ctx context.Context) {
	for {
		k, ok := c.Queue.Get()
		if !ok {
			return
		}
		err := c.Reconcile(ctx, k)
		if err != nil && ctx.Err() == nil {
			c.Log.Warn("reconcile failed, retrying with backoff", "key", k, "err", err)
			c.Queue.AddRateLimited(k)
		} else {
			c.Queue.Forget(k)
		}
		c.Queue.Done(k)
	}
}

// informer is list-then-watch: list everything, enqueue it, then watch from
// the list's resourceVersion. If the watch ends or its version is too old,
// list again. Periodic re-lists act as a resync.
func (c *Controller) informer(ctx context.Context, what, path string, onEvent func([]byte)) {
	backoff := time.Second
	for ctx.Err() == nil {
		rv, err := c.list(ctx, what, path, onEvent)
		if err != nil {
			c.Log.Warn("list failed", "resource", what, "err", err)
			sleep(ctx, backoff)
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = time.Second
		wctx, cancel := context.WithTimeout(ctx, c.Resync)
		err = c.Kube.Watch(wctx, path, rv, func(line []byte) error {
			var head struct {
				Type   string `json:"type"`
				Object struct {
					Metadata api.ObjectMeta `json:"metadata"`
				} `json:"object"`
			}
			if err := json.Unmarshal(line, &head); err != nil {
				return err
			}
			switch head.Type {
			case "ERROR":
				return kube.ErrGone // re-list
			case "BOOKMARK":
				return nil
			}
			onEvent(line)
			return nil
		})
		cancel()
		if err != nil && ctx.Err() == nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, kube.ErrGone) {
			c.Log.Warn("watch ended", "resource", what, "err", err)
			sleep(ctx, backoff)
		}
	}
}

func (c *Controller) list(ctx context.Context, what, path string, onEvent func([]byte)) (string, error) {
	var raw struct {
		Metadata api.ListMeta      `json:"metadata"`
		Items    []json.RawMessage `json:"items"`
	}
	if err := c.Kube.Get(ctx, path, &raw); err != nil {
		return "", err
	}
	for _, it := range raw.Items {
		ev, _ := json.Marshal(map[string]any{"type": "ADDED", "object": it})
		onEvent(ev)
	}
	c.Log.Debug("listed", "resource", what, "count", len(raw.Items), "resourceVersion", raw.Metadata.ResourceVersion)
	return raw.Metadata.ResourceVersion, nil
}

func (c *Controller) onModelServerEvent(line []byte) {
	var ev api.WatchEvent[api.ModelServer]
	if json.Unmarshal(line, &ev) == nil {
		c.Queue.Add(key(ev.Object.Metadata.Namespace, ev.Object.Metadata.Name))
	}
}

// A Deployment changing (pods became ready, or someone edited or deleted it)
// re-queues its owning ModelServer, so status stays current and drift is
// repaired.
func (c *Controller) onDeploymentEvent(line []byte) {
	var ev api.WatchEvent[api.Deployment]
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	for _, o := range ev.Object.Metadata.OwnerReferences {
		if o.Controller && o.Kind == api.Kind {
			c.Queue.Add(key(ev.Object.Metadata.Namespace, o.Name))
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
