package controller

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ashokjangra1003/modelserve-operator/api"
	"github.com/ashokjangra1003/modelserve-operator/internal/kube"
)

const ns = "ml"

func i32(v int32) *int32 { return &v }

func newTest(t *testing.T) (*fakeAPI, *Controller) {
	f := newFakeAPI(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return f, New(kube.New(f.srv.URL), "", log)
}

func sample(name string) api.ModelServer {
	return api.ModelServer{
		APIVersion: api.Group + "/" + api.Version,
		Kind:       api.Kind,
		Metadata:   api.ObjectMeta{Name: name},
		Spec: api.ModelServerSpec{
			ModelName: "sentiment",
			ModelURI:  "file:///models/sentiment.json",
			Image:     "ghcr.io/ashokjangra1003/model-server:0.1.0",
			Replicas:  i32(2),
			CPU:       "250m",
			Memory:    "128Mi",
		},
	}
}

func reconcile(t *testing.T, c *Controller, name string) {
	t.Helper()
	if err := c.Reconcile(context.Background(), ns+"/"+name); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
}

func TestCreatesDeploymentAndServiceOwnedByModelServer(t *testing.T) {
	f, c := newTest(t)
	f.put(t, api.Plural, ns, sample("sentiment"))
	reconcile(t, c, "sentiment")

	var ms api.ModelServer
	f.get(t, api.Plural, ns, "sentiment", &ms)
	var dep api.Deployment
	if !f.get(t, "deployments", ns, "sentiment-model", &dep) {
		t.Fatal("deployment was not created")
	}
	if *dep.Spec.Replicas != 2 || dep.Spec.Template.Spec.Containers[0].Image != ms.Spec.Image {
		t.Fatalf("wrong deployment spec: %+v", dep.Spec)
	}
	if got := dep.Spec.Template.Spec.Containers[0].Resources.Requests["cpu"]; got != "250m" {
		t.Fatalf("cpu request = %q", got)
	}
	if len(dep.Metadata.OwnerReferences) != 1 || dep.Metadata.OwnerReferences[0].UID != ms.Metadata.UID || !dep.Metadata.OwnerReferences[0].Controller {
		t.Fatalf("deployment is not owned by the ModelServer: %+v", dep.Metadata.OwnerReferences)
	}
	var svc api.Service
	if !f.get(t, "services", ns, "sentiment-model", &svc) {
		t.Fatal("service was not created")
	}
	if svc.Spec.Ports[0].TargetPort != 8080 || svc.Spec.Selector[api.InstanceLabel] != "sentiment" {
		t.Fatalf("wrong service spec: %+v", svc.Spec)
	}
	if ms.Status.Phase != "Pending" || ms.Status.URL != "http://sentiment-model.ml.svc/predict" {
		t.Fatalf("status = %+v", ms.Status)
	}
}

func TestStatusBecomesReadyWhenPodsAreReady(t *testing.T) {
	f, c := newTest(t)
	f.put(t, api.Plural, ns, sample("sentiment"))
	reconcile(t, c, "sentiment")

	// Kubernetes reports both pods ready.
	f.mutate("deployments", ns, "sentiment-model", func(o map[string]any) {
		o["status"] = map[string]any{"readyReplicas": 2}
	})
	reconcile(t, c, "sentiment")

	var ms api.ModelServer
	f.get(t, api.Plural, ns, "sentiment", &ms)
	if ms.Status.Phase != "Ready" || ms.Status.ReadyReplicas != 2 || ms.Status.Message != "2/2 replicas ready" {
		t.Fatalf("status = %+v", ms.Status)
	}
	if ms.Status.ObservedGeneration != ms.Metadata.Generation {
		t.Fatalf("observedGeneration %d != generation %d", ms.Status.ObservedGeneration, ms.Metadata.Generation)
	}
}

func TestSpecChangeRollsOutNewImageAndReplicas(t *testing.T) {
	f, c := newTest(t)
	ms := sample("sentiment")
	f.put(t, api.Plural, ns, ms)
	reconcile(t, c, "sentiment")

	ms.Spec.Image = "ghcr.io/ashokjangra1003/model-server:0.2.0"
	ms.Spec.Replicas = i32(5)
	f.put(t, api.Plural, ns, ms)
	reconcile(t, c, "sentiment")

	var dep api.Deployment
	f.get(t, "deployments", ns, "sentiment-model", &dep)
	if *dep.Spec.Replicas != 5 || dep.Spec.Template.Spec.Containers[0].Image != ms.Spec.Image {
		t.Fatalf("deployment not updated: replicas=%d image=%s", *dep.Spec.Replicas, dep.Spec.Template.Spec.Containers[0].Image)
	}
}

func TestReconcileIsIdempotent(t *testing.T) {
	f, c := newTest(t)
	f.put(t, api.Plural, ns, sample("sentiment"))
	reconcile(t, c, "sentiment")
	before := f.writes.Load()
	for i := 0; i < 3; i++ {
		reconcile(t, c, "sentiment")
	}
	if n := f.writes.Load() - before; n != 0 {
		t.Fatalf("reconcile with no changes made %d writes, want 0", n)
	}
}

func TestRepairsManualDrift(t *testing.T) {
	f, c := newTest(t)
	f.put(t, api.Plural, ns, sample("sentiment"))
	reconcile(t, c, "sentiment")

	// Someone scales the Deployment by hand.
	f.mutate("deployments", ns, "sentiment-model", func(o map[string]any) {
		o["spec"].(map[string]any)["replicas"] = 9
	})
	reconcile(t, c, "sentiment")

	var dep api.Deployment
	f.get(t, "deployments", ns, "sentiment-model", &dep)
	if *dep.Spec.Replicas != 2 {
		t.Fatalf("drift not repaired: replicas = %d", *dep.Spec.Replicas)
	}
}

func TestRecreatesDeletedDeployment(t *testing.T) {
	f, c := newTest(t)
	f.put(t, api.Plural, ns, sample("sentiment"))
	reconcile(t, c, "sentiment")
	f.remove("deployments", ns, "sentiment-model")
	reconcile(t, c, "sentiment")
	var dep api.Deployment
	if !f.get(t, "deployments", ns, "sentiment-model", &dep) {
		t.Fatal("deleted deployment was not recreated")
	}
}

func TestInvalidSpecSetsDegradedStatus(t *testing.T) {
	f, c := newTest(t)
	ms := sample("broken")
	ms.Spec.Image = ""
	f.put(t, api.Plural, ns, ms)
	reconcile(t, c, "broken")

	var got api.ModelServer
	f.get(t, api.Plural, ns, "broken", &got)
	if got.Status.Phase != "Degraded" || !strings.Contains(got.Status.Message, "spec.image") {
		t.Fatalf("status = %+v", got.Status)
	}
	var dep api.Deployment
	if f.get(t, "deployments", ns, "broken-model", &dep) {
		t.Fatal("deployment created for an invalid spec")
	}
}

func TestRefusesToAdoptObjectsItDoesNotOwn(t *testing.T) {
	f, c := newTest(t)
	f.put(t, "deployments", ns, api.Deployment{APIVersion: "apps/v1", Kind: "Deployment", Metadata: api.ObjectMeta{Name: "sentiment-model"}})
	f.put(t, api.Plural, ns, sample("sentiment"))
	err := c.Reconcile(context.Background(), ns+"/sentiment")
	if err == nil || !strings.Contains(err.Error(), "not owned") {
		t.Fatalf("err = %v, want a 'not owned' error", err)
	}
}

func TestDeletedModelServerIsNotAnError(t *testing.T) {
	_, c := newTest(t)
	reconcile(t, c, "gone")
}

func TestStaleWriteGetsConflict(t *testing.T) {
	f, c := newTest(t)
	f.put(t, api.Plural, ns, sample("sentiment"))
	reconcile(t, c, "sentiment")
	var dep api.Deployment
	f.get(t, "deployments", ns, "sentiment-model", &dep)
	f.mutate("deployments", ns, "sentiment-model", func(o map[string]any) {}) // another writer
	err := c.Kube.Update(context.Background(), deployCollection(ns)+"/sentiment-model", dep, nil)
	if err == nil || !strings.Contains(err.Error(), kube.ErrConflict.Error()) {
		t.Fatalf("err = %v, want conflict", err)
	}
}

// TestRunEndToEnd starts the real informers and workers against the fake API
// server and checks that creating, scaling and readiness all flow through
// watch events without calling Reconcile directly.
func TestRunEndToEnd(t *testing.T) {
	f, c := newTest(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx, 3); close(done) }()
	defer func() { cancel(); <-done }()

	f.put(t, api.Plural, ns, sample("sentiment"))
	f.put(t, api.Plural, ns, sample("vision"))

	waitFor(t, "deployments created", func() bool {
		var d api.Deployment
		return f.get(t, "deployments", ns, "sentiment-model", &d) && f.get(t, "deployments", ns, "vision-model", &d)
	})

	f.mutate("deployments", ns, "vision-model", func(o map[string]any) {
		o["status"] = map[string]any{"readyReplicas": 2}
	})
	waitFor(t, "vision Ready", func() bool {
		var ms api.ModelServer
		f.get(t, api.Plural, ns, "vision", &ms)
		return ms.Status.Phase == "Ready"
	})

	ms := sample("sentiment")
	ms.Spec.Replicas = i32(4)
	f.mutate(api.Plural, ns, "sentiment", func(o map[string]any) {
		o["spec"].(map[string]any)["replicas"] = 4
	})
	waitFor(t, "sentiment scaled to 4", func() bool {
		var d api.Deployment
		f.get(t, "deployments", ns, "sentiment-model", &d)
		return d.Spec.Replicas != nil && *d.Spec.Replicas == 4
	})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
