---
type: Configuration
title: openstack-glance-operator-kog — configuration
description: The whole chart value surface — the per-resource RestDefinition toggles and the auth-bridge (Keystone-auth proxy) knobs — fully typed by values.schema.json.
resource: oci://ghcr.io/krateo-blueprints/charts/openstack-glance-operator-kog
tags: [krateo, kog, glance, values, auth-bridge]
timestamp: 2026-08-11T00:00:00Z
---

# Configuration

Everything is `chart/values.yaml`, typed by `chart/values.schema.json`. When installed
through a `CompositionDefinition`, the same keys are set under the composition's
`spec` ([examples](./examples.md)).

## Per-resource RestDefinitions (`restdefinitions.*`)

Each Glance resource is a `RestDefinition` you can toggle independently. All three
share the `image.openstack.krateo.io` group and default to enabled.

| key | default | effect |
|---|---|---|
| `restdefinitions.image.enabled` | `true` | Emit the `Image` `RestDefinition` (create metadata / get / delete). |
| `restdefinitions.image.resourceGroup` | `image.openstack.krateo.io` | API group for the generated `Image` CRD. |
| `restdefinitions.image.resourceKind` | `Image` | Kind of the generated `Image` CRD. |
| `restdefinitions.imageimport.enabled` | `true` | Emit the `ImageImport` `RestDefinition` (single-fire web-download import). |
| `restdefinitions.imageimport.resourceGroup` | `image.openstack.krateo.io` | API group for the generated `ImageImport` CRD. |
| `restdefinitions.imageimport.resourceKind` | `ImageImport` | Kind of the generated `ImageImport` CRD. |
| `restdefinitions.imagemember.enabled` | `true` | Emit the `ImageMember` `RestDefinition` (share / get / unshare). |
| `restdefinitions.imagemember.resourceGroup` | `image.openstack.krateo.io` | API group for the generated `ImageMember` CRD. |
| `restdefinitions.imagemember.resourceKind` | `ImageMember` | Kind of the generated `ImageMember` CRD. |

Glance v2 is flat JSON (no envelope), so the Kinds are unprefixed and there is no
Kind-vs-property collision; the `Image` resource updates only its tags, because a
Glance image update is JSON-Patch only (see [api.md](./api.md)).

## The auth-bridge (`authBridge.*`)

A stateless Keystone-auth reverse proxy (openstacksdk). It authenticates with
`clouds.yaml`, discovers the Glance `image` endpoint, and injects a fresh
auto-refreshing `X-Auth-Token` in front of Glance. `upstreamEndpoint` is the one
required user input.

| key | default | effect |
|---|---|---|
| `authBridge.enabled` | `true` | Deploy the auth-bridge proxy (Deployment + Service + ConfigMap). |
| `authBridge.replicaCount` | `1` | Number of auth-bridge replicas. |
| `authBridge.cloudsSecret` | `glance-clouds` | Name of the Secret holding `clouds.yaml` (create with `kubectl create secret generic glance-clouds --from-file=clouds.yaml=clouds.yaml`). |
| `authBridge.credentialRetrySeconds` | `300` | Seconds before the proxy retries credentials Keystone rejected; until then, or until `clouds.yaml` changes, requests get 503 without reaching Keystone. |
| `authBridge.callerToken.required` | `true` | The bridge can require the caller's token. Only an explicit `false` switches it off. See "The caller's token". |
| `authBridge.callerToken.secretName` | `""` | Secret in the release namespace with the accepted tokens. Empty: `<name of the credentials Secret>-caller-token`. |
| `authBridge.callerToken.create` | `true` | Make the Secret with a random value when it isn't there; an existing one is never read or changed. |
| `authBridge.osCloud` | `openstack` | Cloud name in `clouds.yaml` to authenticate as (`OS_CLOUD`). |
| `authBridge.serviceType` | `image` | Keystone catalog service type to discover the endpoint for (`SERVICE_TYPE`). For Glance this is `image`. |
| `authBridge.osInterface` | `internal` | Keystone catalog interface used when discovering the endpoint (`OS_INTERFACE`): `internal`, `public` or `admin`. |
| `authBridge.upstreamEndpoint` | `""` | **The key input.** The upstream Glance image endpoint (e.g. `http://glance-api.openstack.svc.cluster.local:9292`). Leave empty to let openstacksdk discover it from the Keystone catalog. |
| `authBridge.image.repository` | `quay.io/airshipit/openstack-client` | Proxy container image. |
| `authBridge.image.tag` | `2026.1-ubuntu_noble` | Proxy image tag. |
| `authBridge.image.pullPolicy` | `IfNotPresent` | Proxy image pull policy. |
| `authBridge.service.type` | `ClusterIP` | Service type exposing the proxy in-cluster. |
| `authBridge.service.port` | `8080` | Service port the proxy listens on (the OpenAPI `servers[0].url` points here). |
| `authBridge.resources.requests` | `cpu 20m / memory 64Mi` | Proxy container resource requests. |
| `authBridge.resources.limits` | `cpu 500m / memory 256Mi` | Proxy container resource limits. |
| `authBridge.podAnnotations` | `{}` | Annotations added to the proxy pod. |
| `authBridge.nodeSelector` | `{}` | Node selector for the proxy pod. |
| `authBridge.tolerations` | `[]` | Tolerations for the proxy pod. |
| `authBridge.affinity` | `{}` | Affinity rules for the proxy pod. |

**Credential rotation.** `clouds.yaml` is re-read while the proxy runs: a changed password is used within the kubelet's Secret
sync, about a minute, with no restart. `GET /_bridge/ready` is the readiness probe: 200 once the proxy serves. `GET
/_bridge/auth` (with the caller's token) answers 200 when the current credentials yield a token and 503 when they do not. Up to
0.2.0 the probe went through to Glance, so the pod was not Ready while Glance or the sign-in failed. Now it is Ready in both cases:
`helm --wait` and the pod's state no longer show such a failure. The conditions of the resources and `/_bridge/auth` do.

**The caller's token.** The bridge can require the caller's token, and does by default: it answers only requests that carry
an accepted token as `Authorization: Bearer`; anything else gets 401 and does not reach OpenStack. Only the readiness probe
is exempt. The generated controllers send the token of their Configuration's `tokenRef`, so point the `tokenRef` of every
Configuration of this provider at the same Secret:

```yaml
spec:
  authentication:
    bearer:
      tokenRef:
        name: <credentials Secret>-caller-token
        namespace: <release namespace>
        key: token
```

`helm get notes` prints it with the real names. The credentials Secret is `cloudsSecret`. Providers in one
namespace that use the same credentials Secret share one token. Set `authBridge.callerToken.secretName` for a name you choose.

- **Who makes the Secret.** By default a Job of the chart, once, with a random value. A Secret that exists stays as it is
  through every upgrade, also one you made yourself, and charts installed at the same moment with the same name share the one
  that was made first. The value is in no rendered manifest, no values and no Helm record, and `helm template` prints the same
  text every time. The Secret belongs to no release and stays after an uninstall, also
  of the chart that made it, because other providers may use it; delete it when none does. With `authBridge.callerToken.create: false` you make it: a random value
  of at least 32 characters under the key `token`.
- **What that Job may do.** Its ServiceAccount has a Role with `create` on Secrets in the release's namespace: it can't read,
  change or delete one, and has no right in another namespace. Mind this where several parties share the namespace. The Job runs
  only during an install or an upgrade; the ServiceAccount and the Role stay until the chart is uninstalled. `create: false`
  renders none of the three.
- **No Secret, or no usable token in it:** the bridge runs and refuses every caller with 401. Its log says so: `caller tokens in
  /etc/caller-token: 0 accepted: every caller is refused`. If the Job could not make the Secret, the Job is `Failed` and its log
  names the answer of the API server. Tokens of fewer than 32 characters are not accepted; the log names the key, never the value.
- **Changing the token without a gap.** Every key of the Secret is an accepted token, and the Secret is re-read while the
  bridge runs. Add the new token under a second key, wait until the bridge has it, point `tokenRef` at that key, then remove
  the old key. **A key you forget stays valid**: the old token works until its key is removed. The bridge follows a change of the
  Secret within the kubelet's sync, about a minute and at most two and a half with the kubelet's defaults; its log then says how
  many tokens are accepted.
- **Who can call the bridge.** Whoever can read Secrets in the provider's namespace can call the bridge. Keep that right to those who
  need it. When somebody who had it leaves, change the token and the password in the clouds Secret: the token alone isn't enough.
- **Switching it off.** Only `authBridge.callerToken.required: false` does.

**Upgrading from a release without the caller's token.** Without a gap, before the upgrade:

1. Make the Secret `<credentials Secret>-caller-token` in the release's namespace, with a random value of at least 32 characters
   under the key `token`.
2. Point the `tokenRef` of every Configuration at it and wait until the resources are Ready.
3. Upgrade. The new bridge starts with that Secret. With a name of your own, set `authBridge.callerToken.secretName` in the same upgrade.

Or upgrade first and then point every `tokenRef` at the Secret the chart made. In between the bridge answers 401: resources
are no longer Ready and their conditions name the 401, nothing in OpenStack changes, and they go on by themselves once the token is right.
That goes for objects ordered meanwhile too: a 401 means that nothing was created, and the order is sent again.

## ServiceAccount and naming

| key | default | effect |
|---|---|---|
| `serviceAccount.create` | `false` | Create a ServiceAccount for the release. |
| `serviceAccount.name` | `""` | Name of the ServiceAccount to use (generated if empty and `create` is true). |
| `nameOverride` | `""` | Override the chart name used in resource names. |
| `fullnameOverride` | `""` | Override the fully qualified app name used in resource names. |
