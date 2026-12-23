// Package api holds the ModelServer custom resource and the small subset of
// built-in Kubernetes types (Deployment, Service) that the operator manages.
//
// The types are written by hand instead of importing k8s.io/api so the
// operator has zero dependencies outside the Go standard library.
package api

const (
	Group   = "ml.ashokjangra.dev"
	Version = "v1alpha1"
	Kind    = "ModelServer"
	Plural  = "modelservers"

	// ManagedByLabel marks every object this operator creates.
	ManagedByLabel = "app.kubernetes.io/managed-by"
	ManagedByValue = "modelserve-operator"
	// InstanceLabel links a child object back to its ModelServer.
	InstanceLabel = "ml.ashokjangra.dev/modelserver"
)

// ObjectMeta is the subset of metav1.ObjectMeta the operator reads and writes.
type ObjectMeta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace,omitempty"`
	UID               string            `json:"uid,omitempty"`
	ResourceVersion   string            `json:"resourceVersion,omitempty"`
	Generation        int64             `json:"generation,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	OwnerReferences   []OwnerReference  `json:"ownerReferences,omitempty"`
	DeletionTimestamp *string           `json:"deletionTimestamp,omitempty"`
}

type OwnerReference struct {
	APIVersion         string `json:"apiVersion"`
	Kind               string `json:"kind"`
	Name               string `json:"name"`
	UID                string `json:"uid"`
	Controller         bool   `json:"controller"`
	BlockOwnerDeletion bool   `json:"blockOwnerDeletion"`
}

type ListMeta struct {
	ResourceVersion string `json:"resourceVersion,omitempty"`
}

// ---------- ModelServer (custom resource) ----------

type ModelServer struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   ObjectMeta        `json:"metadata"`
	Spec       ModelServerSpec   `json:"spec"`
	Status     ModelServerStatus `json:"status,omitempty"`
}

type ModelServerSpec struct {
	// ModelName is a human name for the model, e.g. "sentiment".
	ModelName string `json:"modelName"`
	// ModelURI says where the model server loads weights from.
	ModelURI string `json:"modelURI,omitempty"`
	// Image is the model-serving container image.
	Image string `json:"image"`
	// Replicas is the number of serving pods. Defaults to 1.
	Replicas *int32 `json:"replicas,omitempty"`
	// Port the container listens on. Defaults to 8080.
	Port int32 `json:"port,omitempty"`
	// CPU and Memory requests, e.g. "250m" and "256Mi". Optional.
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
}

type ModelServerStatus struct {
	Phase              string `json:"phase,omitempty"` // Pending | Ready | Degraded
	ReadyReplicas      int32  `json:"readyReplicas"`
	URL                string `json:"url,omitempty"`
	ObservedGeneration int64  `json:"observedGeneration,omitempty"`
	Message            string `json:"message,omitempty"`
}

type ModelServerList struct {
	Metadata ListMeta      `json:"metadata"`
	Items    []ModelServer `json:"items"`
}

// ---------- Deployment (apps/v1, subset) ----------

type Deployment struct {
	APIVersion string           `json:"apiVersion"`
	Kind       string           `json:"kind"`
	Metadata   ObjectMeta       `json:"metadata"`
	Spec       DeploymentSpec   `json:"spec"`
	Status     DeploymentStatus `json:"status,omitempty"`
}

type DeploymentSpec struct {
	Replicas *int32          `json:"replicas,omitempty"`
	Selector LabelSelector   `json:"selector"`
	Template PodTemplateSpec `json:"template"`
}

type DeploymentStatus struct {
	ReadyReplicas      int32 `json:"readyReplicas,omitempty"`
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

type DeploymentList struct {
	Metadata ListMeta     `json:"metadata"`
	Items    []Deployment `json:"items"`
}

type LabelSelector struct {
	MatchLabels map[string]string `json:"matchLabels"`
}

type PodTemplateSpec struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     PodSpec    `json:"spec"`
}

type PodSpec struct {
	Containers []Container `json:"containers"`
}

type Container struct {
	Name           string               `json:"name"`
	Image          string               `json:"image"`
	Ports          []ContainerPort      `json:"ports,omitempty"`
	Env            []EnvVar             `json:"env,omitempty"`
	Resources      ResourceRequirements `json:"resources,omitempty"`
	ReadinessProbe *Probe               `json:"readinessProbe,omitempty"`
}

type ContainerPort struct {
	Name          string `json:"name,omitempty"`
	ContainerPort int32  `json:"containerPort"`
}

type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type ResourceRequirements struct {
	Requests map[string]string `json:"requests,omitempty"`
}

type Probe struct {
	HTTPGet *HTTPGetAction `json:"httpGet,omitempty"`
}

type HTTPGetAction struct {
	Path string `json:"path"`
	Port int32  `json:"port"`
}

// ---------- Service (core/v1, subset) ----------

type Service struct {
	APIVersion string      `json:"apiVersion"`
	Kind       string      `json:"kind"`
	Metadata   ObjectMeta  `json:"metadata"`
	Spec       ServiceSpec `json:"spec"`
}

type ServiceSpec struct {
	Selector map[string]string `json:"selector"`
	Ports    []ServicePort     `json:"ports"`
	// ClusterIP is set by the API server; kept so updates don't clear it.
	ClusterIP string `json:"clusterIP,omitempty"`
}

type ServicePort struct {
	Name       string `json:"name,omitempty"`
	Port       int32  `json:"port"`
	TargetPort int32  `json:"targetPort"`
}

// ---------- watch ----------

// WatchEvent is one line of a Kubernetes watch stream. Object is decoded by
// the caller because its type depends on the resource being watched.
type WatchEvent[T any] struct {
	Type   string `json:"type"` // ADDED | MODIFIED | DELETED | BOOKMARK | ERROR
	Object T      `json:"object"`
}
