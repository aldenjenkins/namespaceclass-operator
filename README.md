# NamespaceClass operator

![Terminal demo](docs/demo.svg)

A cluster-scoped `NamespaceClass` (`aldenjenkins.com/v1`, short name `nsclass`) lists Kubernetes manifests. A Namespace opts in by setting the label `namespaceclass.aldenjenkins.com/name` to the class name. The controller's unit of work is the Namespace: creating it, changing its label, and editing the class all go through the same apply-and-prune path.

I considered this takehome assignment to be for a hypothetical internal-only, company-owned operator, which would not be publicly distributed as OSS, so it uses `namespaceclasses.aldenjenkins.com/v1` instead of the GA convention starting at `v1alpha1`. It's a stylistic decision I made, but it was intentional by me, because `v1alpha1` tells outside clients that the API may still change underneath them. This operator has no outside clients: the controller and the clusters that run it are updated together, so a breaking change is a coordinated change rather than a compatibility promise to third parties.

```yaml
apiVersion: aldenjenkins.com/v1
kind: NamespaceClass
metadata:
  name: public-network
spec:
  resources:
    - apiVersion: networking.k8s.io/v1
      kind: NetworkPolicy
      metadata:
        name: allow-public-ingress
      spec:
        podSelector: {}
        policyTypes: ["Ingress"]
        ingress: [{}]
---
apiVersion: v1
kind: Namespace
metadata:
  name: web-portal
  labels:
    namespaceclass.aldenjenkins.com/name: public-network
```

`config/samples/v1_namespaceclass.yaml` has the same shape with a second class, `internal-network`.

## Behavior

Each template must include `apiVersion`, `kind`, and `metadata.name`. Namespaced objects are applied in the labeled Namespace. A `metadata.namespace` value in the template is replaced. Cluster-scoped objects are rewritten to a name unique to that Namespace, `{template name}-{namespace}-{6 hex chars}`, truncated to 253 characters. The hash covers the Namespace and the template name, so two Namespaces cannot claim the same object and hyphenated names cannot collide. The original template name and source Namespace are stored in annotations.

Applied objects carry `namespaceclass.aldenjenkins.com/managed=true` and `namespaceclass.aldenjenkins.com/class=<class name>`. The Namespace stores `namespaceclass.aldenjenkins.com/inventory`, a JSON list of `apiVersion`, `kind`, `namespace`, and `name` for everything the controller applied. Apply uses server-side apply with field manager `namespaceclass-operator` and forced ownership.

Prune runs only after every desired object has been applied. Objects that were in the inventory and are absent from the new desired set are deleted. That covers a class edit, a label change onto another class, and removal of the label. Removing the label also clears the inventory annotation.

While a class produces any cluster-scoped object, the Namespace gets the finalizer `namespaceclass.aldenjenkins.com/finalizer`. On Namespace deletion the controller deletes those cluster-scoped objects and then removes the finalizer. Namespaced objects disappear with the Namespace.

A missing class, or a template that cannot be rendered (empty manifest, missing `apiVersion`, `kind`, or `metadata.name`, an unknown resource, or a duplicate object), leaves the current objects in place and requeues. A failed apply also returns before prune, so a partial update does not delete the previous set.

`Synced` and `Cleared` are recorded when that reconcile changes the inventory annotation or the finalizer. A later reconcile that finds the same desired set does not emit them again. `ClassNotFound` and `InvalidClass` are recorded on each reconcile that hits that condition.

| Situation | Namespace event | Result |
| --- | --- | --- |
| Class applied or changed | `Synced` | Desired objects exist; stale inventory entries are gone |
| Label removed | `Cleared` | Managed objects from the inventory are deleted |
| Class object missing | `ClassNotFound` | Existing objects stay; retry after 30s |
| Template cannot be rendered | `InvalidClass` | Existing objects stay; nothing from that class is applied |

Namespaces that still select a class are reconciled again every minute.

`NamespaceClass` has a status subresource and a `conditions` field. The controller does not write status. The objects in the cluster, the inventory annotation, and the Namespace events are the observed state.

## Labels and annotations

| Key | On | Meaning |
| --- | --- | --- |
| `namespaceclass.aldenjenkins.com/name` | Namespace | Class to apply. The value is `NamespaceClass.metadata.name`. |
| `namespaceclass.aldenjenkins.com/managed` | Applied object | Set to `true` by this controller. |
| `namespaceclass.aldenjenkins.com/class` | Applied object | Class that produced the object. |
| `namespaceclass.aldenjenkins.com/inventory` | Namespace | JSON inventory of applied objects. |
| `namespaceclass.aldenjenkins.com/source-namespace` | Cluster-scoped object | Namespace whose class created it. |
| `namespaceclass.aldenjenkins.com/source-name` | Cluster-scoped object | `metadata.name` from the template, before the per-namespace rewrite. |
| `namespaceclass.aldenjenkins.com/finalizer` | Namespace | Present while cluster-scoped objects from the class still need cleanup. |

## Run it

Go 1.26 or newer, Docker, and kubectl. `make kind` creates a Kind cluster, loads the manager image, installs the CRD, and deploys the controller. Then:

```sh
kubectl apply -k config/samples/
kubectl -n web-portal get networkpolicy
```

Change `web-portal`'s label to `internal-network` and the public policy is deleted and the VPN policy is created. `make kind-destroy` deletes that cluster.

To point at a cluster already in the kubeconfig:

```sh
make docker-build docker-push IMG=<registry>/namespaceclass-operator:tag
make deploy IMG=<registry>/namespaceclass-operator:tag
```

Controller logs:

```sh
kubectl logs -n namespaceclass-operator-system deploy/namespaceclass-operator-controller-manager -c manager -f
```

## Getting Started

### Prerequisites
- go version v1.24.6+
- docker version 17.03+.
- kubectl version v1.11.3+.
- Access to a Kubernetes v1.11.3+ cluster.

### To Deploy on the cluster
**Build and push your image to the location specified by `IMG`:**

```sh
make docker-build docker-push IMG=<some-registry>/namespaceclass-operator:tag
```

**NOTE:** This image ought to be published in the personal registry you specified.
And it is required to have access to pull the image from the working environment.
Make sure you have the proper permission to the registry if the above commands don’t work.

**Install the CRDs into the cluster:**

```sh
make install
```

**Deploy the Manager to the cluster with the image specified by `IMG`:**

```sh
make deploy IMG=<some-registry>/namespaceclass-operator:tag
```

> **NOTE**: If you encounter RBAC errors, you may need to grant yourself cluster-admin
privileges or be logged in as admin.

**Create instances of your solution**
You can apply the samples (examples) from the config/sample:

```sh
kubectl apply -k config/samples/
```

>**NOTE**: Ensure that the samples has default values to test it out.

### To Uninstall
**Delete the instances (CRs) from the cluster:**

```sh
kubectl delete -k config/samples/
```

**Delete the APIs(CRDs) from the cluster:**

```sh
make uninstall
```

**UnDeploy the controller from the cluster:**

```sh
make undeploy
```

## Project Distribution

Following the options to release and provide this solution to the users.

### By providing a bundle with all YAML files

1. Build the installer for the image built and published in the registry:

```sh
make build-installer IMG=<some-registry>/namespaceclass-operator:tag
```

**NOTE:** The makefile target mentioned above generates an 'install.yaml'
file in the dist directory. This file contains all the resources built
with Kustomize, which are necessary to install this project without its
dependencies.

2. Using the installer

Users can just run 'kubectl apply -f <URL for YAML BUNDLE>' to install
the project, i.e.:

```sh
kubectl apply -f https://raw.githubusercontent.com/<org>/namespaceclass-operator/<tag or branch>/dist/install.yaml
```

### By providing a Helm Chart

1. Build the chart using the optional helm plugin

```sh
kubebuilder edit --plugins=helm/v2-alpha
```

2. See that a chart was generated under 'dist/chart', and users
can obtain this solution from there.

**NOTE:** If you change the project, you need to update the Helm Chart
using the same command above to sync the latest changes. Furthermore,
if you create webhooks, you need to use the above command with
the '--force' flag and manually ensure that any custom configuration
previously added to 'dist/chart/values.yaml' or 'dist/chart/manager/manager.yaml'
is manually re-applied afterwards.

## Contributing
// TODO(user): Add detailed information on how you would like others to contribute to this project

**NOTE:** Run `make help` for more information on all potential `make` targets

More information can be found via the [Kubebuilder Documentation](https://book.kubebuilder.io/introduction.html)

## License

Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

