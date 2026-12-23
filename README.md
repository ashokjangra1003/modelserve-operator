# modelserve-operator

A Kubernetes Operator, written in Go, that deploys machine-learning models as a service.

You create a `ModelServer` custom resource. The operator creates and manages a **Deployment** of model-serving pods and a **Service** in front of them, and reports progress in the resource's **status**. Change the spec and it rolls out the change. Edit or delete what it manages and it repairs it.

```yaml
apiVersion: ml.ashokjangra.dev/v1alpha1
kind: ModelServer
metadata:
  name: sentiment
spec:
  modelName: sentiment
  image: model-server:dev
  replicas: 2
```

```
$ kubectl get modelservers
NAME        MODEL       REPLICAS   READY   PHASE   AGE
sentiment   sentiment   2          2       Ready   41s
```

The repository also contains the model it serves: a small text classifier trained in Go, and an HTTP server for it.

## Why no client-go or kubebuilder?

The operator talks to the Kubernetes REST API directly with `net/http`, and the project uses **only the Go standard library**. I did this on purpose, to understand and show what client-go and controller-runtime do underneath:

| Piece | What it does here | The library equivalent |
|---|---|---|
| `internal/kube` | GET, POST, PUT, the `status` subresource, and streaming `?watch=1` | client-go REST client |
| `Controller.informer` | list, then watch from the list's `resourceVersion`; re-list on `410 Gone`, errors and on a timer | informer / reflector |
| `internal/queue` | deduplicating work queue; a key is never processed by two workers at once; per-key exponential backoff | `workqueue.RateLimitingInterface` |
| `Controller.Reconcile` | level-based, idempotent reconcile loop | `reconcile.Reconciler` |

## How it works

```
ModelServer events ─┐
                    ├─► work queue ─► N worker goroutines ─► Reconcile(namespace/name)
Deployment events ──┘   (dedup, backoff)                       │
                                                               ├─ validate spec (bad spec → status Degraded)
                                                               ├─ create or update the Deployment
                                                               ├─ create or update the Service
                                                               └─ write status: Pending / Ready, readyReplicas, URL
```

Design choices:
- **Owner references.** The Deployment and Service point to their ModelServer, so Kubernetes' garbage collector deletes them when it's deleted. No finalizer needed.
- **Optimistic concurrency.** Updates send the `resourceVersion` that was read. If another client wrote first, the API server returns `409`, and the key is retried with backoff.
- **No pointless writes.** The operator compares only the fields it owns, and writes status only when it changed. A reconcile with nothing to do makes zero API writes, and a test checks this.
- **No adopting.** If a Deployment with the same name exists but isn't owned by this ModelServer, the operator refuses to touch it.
- **Watching children.** Deployment events re-queue the owning ModelServer, so status turns `Ready` when pods become ready, and manual edits are reverted.
- **Least privilege.** The RBAC role grants only the verbs the code uses.

## The model

`internal/model` is a bag-of-words **logistic-regression** classifier trained with gradient descent and L2 regularisation, on a small labelled set of shop reviews (`data/reviews.json`).

```
$ go run ./cmd/train
trained on 40 examples, vocabulary 135 words
train accuracy 1.00, held-out accuracy 0.90 (10 examples)
saved models/sentiment.json
```

It's a toy dataset (50 reviews), so the numbers show that the pipeline works, not that it's a production-quality model.

`cmd/model-server` loads the weights and serves:

```
POST /predict   {"text": "great quality and fast delivery"}
                → {"label": "positive", "probability": 0.977}
POST /predict   {"texts": ["...", "..."]}           (batch, up to 256)
GET  /healthz   readiness probe used by the Deployment
GET  /metadata  model name, vocabulary size, request count
```

It shuts down gracefully on SIGTERM, so in-flight requests finish when Kubernetes stops a pod.

## Run it

**Tests** (no cluster needed). The controller tests run against an in-memory fake API server that implements resourceVersion checks, 409 conflicts, generation bumps, the status subresource, list and watch:

```
make test        # go vet + go test -race
```

**On a local cluster** with [kind](https://kind.sigs.k8s.io/) and Docker:

```
kind create cluster
make kind-load   # build both images and load them into kind
make deploy      # CRD, RBAC, operator
make sample      # create the "sentiment" ModelServer
kubectl get modelservers -w
kubectl run curl --image=curlimages/curl --rm -it --restart=Never -- \
  curl -s -X POST http://sentiment-model.default.svc/predict -d '{"text":"love this jacket"}'
```

**Operator on your laptop** against any cluster: `kubectl proxy --port=8001` in one terminal, `make run-local` in another.

CI (`.github/workflows/ci.yml`) runs gofmt, vet and the race-enabled tests, then an end-to-end job that creates a kind cluster, deploys everything, waits for `Ready` and calls the model through its Service.

## Tests

| Test | Checks |
|---|---|
| CreatesDeploymentAndServiceOwnedByModelServer | children created with the right spec, resources and owner reference |
| StatusBecomesReadyWhenPodsAreReady | status follows the Deployment's ready replicas; observedGeneration set |
| SpecChangeRollsOutNewImageAndReplicas | spec edits update the Deployment |
| ReconcileIsIdempotent | 3 extra reconciles make 0 writes |
| RepairsManualDrift / RecreatesDeletedDeployment | self-healing |
| InvalidSpecSetsDegradedStatus | bad spec reported in status, nothing deployed |
| RefusesToAdoptObjectsItDoesNotOwn | never takes over someone else's Deployment |
| StaleWriteGetsConflict | optimistic concurrency |
| RunEndToEnd | real informers and 3 workers: create two models, readiness, scaling, all through watch events |
| queue tests | dedup, re-queue while processing, one key never on two workers, backoff, shutdown |
| model tests | training accuracy, held-out accuracy, save/load, HTTP API and bad requests |

## Layout

```
api/                  ModelServer type and the Deployment/Service subset used
internal/kube/        REST client: get, create, update, watch
internal/queue/       work queue with dedup and backoff
internal/controller/  reconcile loop, informers, desired-state builders, tests + fake API server
internal/model/       classifier: train, save, load, HTTP server
cmd/operator          the operator
cmd/model-server      the model-serving container
cmd/train             trains the model
config/               CRD, RBAC, operator Deployment, sample
```

## What I'd add next

- Leader election (a Lease object), so two operator replicas can run safely.
- Conditions (`Available`, `Progressing`) in status instead of a single phase.
- A HorizontalPodAutoscaler per ModelServer.
- Rewriting it with kubebuilder/controller-runtime to compare the two approaches.
