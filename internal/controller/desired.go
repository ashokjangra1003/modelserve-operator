package controller

import (
	"fmt"

	"github.com/ashokjangra1003/modelserve-operator/api"
)

const (
	defaultPort     int32 = 8080
	defaultReplicas int32 = 1
	containerName         = "model-server"
)

func replicasOf(ms *api.ModelServer) int32 {
	if ms.Spec.Replicas == nil {
		return defaultReplicas
	}
	return *ms.Spec.Replicas
}

func portOf(ms *api.ModelServer) int32 {
	if ms.Spec.Port == 0 {
		return defaultPort
	}
	return ms.Spec.Port
}

// childName is the name of the Deployment and the Service of a ModelServer.
func childName(ms *api.ModelServer) string { return ms.Metadata.Name + "-model" }

func labelsFor(ms *api.ModelServer) map[string]string {
	return map[string]string{
		api.ManagedByLabel:       api.ManagedByValue,
		api.InstanceLabel:        ms.Metadata.Name,
		"app.kubernetes.io/name": "model-server",
	}
}

// ownerRef makes the ModelServer the controlling owner, so Kubernetes'
// garbage collector deletes the Deployment and Service when it is deleted.
func ownerRef(ms *api.ModelServer) api.OwnerReference {
	return api.OwnerReference{
		APIVersion:         api.Group + "/" + api.Version,
		Kind:               api.Kind,
		Name:               ms.Metadata.Name,
		UID:                ms.Metadata.UID,
		Controller:         true,
		BlockOwnerDeletion: true,
	}
}

func desiredDeployment(ms *api.ModelServer) api.Deployment {
	r := replicasOf(ms)
	port := portOf(ms)
	lbl := labelsFor(ms)
	c := api.Container{
		Name:  containerName,
		Image: ms.Spec.Image,
		Ports: []api.ContainerPort{{Name: "http", ContainerPort: port}},
		Env: []api.EnvVar{
			{Name: "MODEL_NAME", Value: ms.Spec.ModelName},
			{Name: "MODEL_URI", Value: ms.Spec.ModelURI},
			{Name: "PORT", Value: fmt.Sprint(port)},
		},
		ReadinessProbe: &api.Probe{HTTPGet: &api.HTTPGetAction{Path: "/healthz", Port: port}},
	}
	if ms.Spec.CPU != "" || ms.Spec.Memory != "" {
		c.Resources.Requests = map[string]string{}
		if ms.Spec.CPU != "" {
			c.Resources.Requests["cpu"] = ms.Spec.CPU
		}
		if ms.Spec.Memory != "" {
			c.Resources.Requests["memory"] = ms.Spec.Memory
		}
	}
	return api.Deployment{
		APIVersion: "apps/v1",
		Kind:       "Deployment",
		Metadata: api.ObjectMeta{
			Name:            childName(ms),
			Namespace:       ms.Metadata.Namespace,
			Labels:          lbl,
			OwnerReferences: []api.OwnerReference{ownerRef(ms)},
		},
		Spec: api.DeploymentSpec{
			Replicas: &r,
			Selector: api.LabelSelector{MatchLabels: map[string]string{api.InstanceLabel: ms.Metadata.Name}},
			Template: api.PodTemplateSpec{
				Metadata: api.ObjectMeta{Labels: lbl},
				Spec:     api.PodSpec{Containers: []api.Container{c}},
			},
		},
	}
}

func desiredService(ms *api.ModelServer) api.Service {
	port := portOf(ms)
	return api.Service{
		APIVersion: "v1",
		Kind:       "Service",
		Metadata: api.ObjectMeta{
			Name:            childName(ms),
			Namespace:       ms.Metadata.Namespace,
			Labels:          labelsFor(ms),
			OwnerReferences: []api.OwnerReference{ownerRef(ms)},
		},
		Spec: api.ServiceSpec{
			Selector: map[string]string{api.InstanceLabel: ms.Metadata.Name},
			Ports:    []api.ServicePort{{Name: "http", Port: 80, TargetPort: port}},
		},
	}
}

// deploymentDrift reports whether the fields the operator owns differ from
// what is in the cluster. Fields set by Kubernetes itself are ignored, so the
// operator doesn't fight the API server's defaults.
func deploymentDrift(have, want *api.Deployment) bool {
	if have.Spec.Replicas == nil || *have.Spec.Replicas != *want.Spec.Replicas {
		return true
	}
	if len(have.Spec.Template.Spec.Containers) != 1 {
		return true
	}
	hc, wc := have.Spec.Template.Spec.Containers[0], want.Spec.Template.Spec.Containers[0]
	if hc.Image != wc.Image || len(hc.Ports) != 1 || hc.Ports[0].ContainerPort != wc.Ports[0].ContainerPort {
		return true
	}
	if !envEqual(hc.Env, wc.Env) || !mapEqual(hc.Resources.Requests, wc.Resources.Requests) {
		return true
	}
	return false
}

func serviceDrift(have, want *api.Service) bool {
	if len(have.Spec.Ports) != 1 {
		return true
	}
	return have.Spec.Ports[0].TargetPort != want.Spec.Ports[0].TargetPort ||
		have.Spec.Ports[0].Port != want.Spec.Ports[0].Port ||
		!mapEqual(have.Spec.Selector, want.Spec.Selector)
}

func envEqual(a, b []api.EnvVar) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func mapEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func ownedBy(meta api.ObjectMeta, ms *api.ModelServer) bool {
	for _, o := range meta.OwnerReferences {
		if o.Controller && o.UID == ms.Metadata.UID {
			return true
		}
	}
	return false
}
