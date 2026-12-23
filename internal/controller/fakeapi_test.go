package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// fakeAPI is a tiny in-memory Kubernetes API server: enough of the real
// behaviour (resourceVersion, 409 on stale writes, generation bumps on spec
// changes, status subresource, list and watch) to test the operator end to
// end without a cluster.
type fakeAPI struct {
	mu     sync.Mutex
	rv     int
	uid    int
	objs   map[string]map[string]any // "resource/ns/name" -> object
	events []fakeEvent
	subs   map[chan fakeEvent]string // chan -> resource
	writes atomic.Int64
	srv    *httptest.Server
}

type fakeEvent struct {
	rv       int
	resource string
	ns       string
	line     []byte
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{objs: map[string]map[string]any{}, subs: map[chan fakeEvent]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

type route struct{ resource, ns, name, sub string }

func parse(path string) route {
	seg := strings.Split(strings.Trim(path, "/"), "/")
	for i, s := range seg {
		if s == "namespaces" && i+2 < len(seg) {
			r := route{ns: seg[i+1], resource: seg[i+2]}
			if i+3 < len(seg) {
				r.name = seg[i+3]
			}
			if i+4 < len(seg) {
				r.sub = seg[i+4]
			}
			return r
		}
	}
	return route{resource: seg[len(seg)-1]} // cluster-wide collection
}

func meta(o map[string]any) map[string]any {
	m, _ := o["metadata"].(map[string]any)
	if m == nil {
		m = map[string]any{}
		o["metadata"] = m
	}
	return m
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	rt := parse(r.URL.Path)
	if r.Method == http.MethodGet && rt.name == "" {
		if r.URL.Query().Get("watch") == "1" {
			f.watch(w, r, rt)
			return
		}
		f.list(w, rt)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodGet:
		o, ok := f.objs[rt.resource+"/"+rt.ns+"/"+rt.name]
		if !ok {
			http.Error(w, "not found", 404)
			return
		}
		writeJSON(w, 200, o)
	case http.MethodPost:
		var o map[string]any
		_ = json.NewDecoder(r.Body).Decode(&o)
		m := meta(o)
		name, _ := m["name"].(string)
		k := rt.resource + "/" + rt.ns + "/" + name
		if _, exists := f.objs[k]; exists {
			http.Error(w, "already exists", 409)
			return
		}
		f.uid++
		m["uid"] = fmt.Sprintf("uid-%d", f.uid)
		m["namespace"] = rt.ns
		m["generation"] = 1
		f.store(k, rt, o, "ADDED")
		writeJSON(w, 201, o)
	case http.MethodPut:
		var o map[string]any
		_ = json.NewDecoder(r.Body).Decode(&o)
		k := rt.resource + "/" + rt.ns + "/" + rt.name
		cur, ok := f.objs[k]
		if !ok {
			http.Error(w, "not found", 404)
			return
		}
		if meta(o)["resourceVersion"] != meta(cur)["resourceVersion"] {
			http.Error(w, "the object has been modified", 409)
			return
		}
		var next map[string]any
		if rt.sub == "status" { // status subresource: only status changes
			next = clone(cur)
			next["status"] = o["status"]
		} else { // main resource: status is kept, spec change bumps generation
			next = o
			next["status"] = cur["status"]
			gen := toInt(meta(cur)["generation"])
			if !jsonEqual(cur["spec"], o["spec"]) {
				gen++
			}
			meta(next)["generation"] = gen
			meta(next)["uid"] = meta(cur)["uid"]
		}
		f.store(k, rt, next, "MODIFIED")
		writeJSON(w, 200, next)
	default:
		http.Error(w, "method not allowed", 405)
	}
}

// store must be called with f.mu held.
func (f *fakeAPI) store(k string, rt route, o map[string]any, typ string) {
	f.rv++
	f.writes.Add(1)
	meta(o)["resourceVersion"] = strconv.Itoa(f.rv)
	f.objs[k] = o
	line, _ := json.Marshal(map[string]any{"type": typ, "object": o})
	ev := fakeEvent{rv: f.rv, resource: rt.resource, ns: rt.ns, line: line}
	f.events = append(f.events, ev)
	for ch, res := range f.subs {
		if res == rt.resource {
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

func (f *fakeAPI) list(w http.ResponseWriter, rt route) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := []map[string]any{}
	for k, o := range f.objs {
		if strings.HasPrefix(k, rt.resource+"/") && (rt.ns == "" || strings.HasPrefix(k, rt.resource+"/"+rt.ns+"/")) {
			items = append(items, o)
		}
	}
	writeJSON(w, 200, map[string]any{"metadata": map[string]any{"resourceVersion": strconv.Itoa(f.rv)}, "items": items})
}

func (f *fakeAPI) watch(w http.ResponseWriter, r *http.Request, rt route) {
	from, _ := strconv.Atoi(r.URL.Query().Get("resourceVersion"))
	ch := make(chan fakeEvent, 256)
	f.mu.Lock()
	var backlog []fakeEvent
	for _, ev := range f.events {
		if ev.rv > from && ev.resource == rt.resource {
			backlog = append(backlog, ev)
		}
	}
	f.subs[ch] = rt.resource
	f.mu.Unlock()
	defer func() { f.mu.Lock(); delete(f.subs, ch); f.mu.Unlock() }()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	fl := w.(http.Flusher)
	send := func(ev fakeEvent) {
		if rt.ns == "" || ev.ns == rt.ns {
			_, _ = w.Write(append(ev.line, '\n'))
			fl.Flush()
		}
	}
	for _, ev := range backlog {
		send(ev)
	}
	fl.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			send(ev)
		}
	}
}

// ---------- helpers for tests ----------

func (f *fakeAPI) put(t *testing.T, resource, ns string, obj any) {
	t.Helper()
	b, _ := json.Marshal(obj)
	var o map[string]any
	_ = json.Unmarshal(b, &o)
	f.mu.Lock()
	defer f.mu.Unlock()
	m := meta(o)
	name := m["name"].(string)
	k := resource + "/" + ns + "/" + name
	if cur, ok := f.objs[k]; ok {
		m["uid"] = meta(cur)["uid"]
		m["generation"] = toInt(meta(cur)["generation"]) + 1
	} else {
		f.uid++
		m["uid"] = fmt.Sprintf("uid-%d", f.uid)
		m["generation"] = 1
	}
	m["namespace"] = ns
	f.store(k, route{resource: resource, ns: ns, name: name}, o, "ADDED")
}

func (f *fakeAPI) get(t *testing.T, resource, ns, name string, out any) bool {
	t.Helper()
	f.mu.Lock()
	o, ok := f.objs[resource+"/"+ns+"/"+name]
	var b []byte
	if ok {
		b, _ = json.Marshal(o)
	}
	f.mu.Unlock()
	if ok {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
	}
	return ok
}

// mutate edits a stored object as another client would (bumping its
// resourceVersion and sending a watch event).
func (f *fakeAPI) mutate(resource, ns, name string, fn func(o map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := resource + "/" + ns + "/" + name
	o := clone(f.objs[k])
	fn(o)
	f.store(k, route{resource: resource, ns: ns, name: name}, o, "MODIFIED")
}

func (f *fakeAPI) remove(resource, ns, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objs, resource+"/"+ns+"/"+name)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func clone(o map[string]any) map[string]any {
	b, _ := json.Marshal(o)
	var c map[string]any
	_ = json.Unmarshal(b, &c)
	return c
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}
