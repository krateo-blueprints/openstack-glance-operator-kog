---
type: Log
title: openstack-glance-operator-kog — log
description: Curated chronological history of openstack-glance-operator-kog — notable changes and decisions, not a generated changelog.
resource: oci://ghcr.io/krateo-blueprints/charts/openstack-glance-operator-kog
tags: [krateo, kog, glance, log, history]
timestamp: 2026-11-18T00:00:00Z
---

# Log

Curated history; release notes live in GitHub Releases.

## 0.3.0 — the caller's token of the auth-bridge

- **What:** the auth-bridge can require the caller's token (`authBridge.callerToken`), and does by default. A Job of the chart makes the
  Secret once; or you name one of your own. See "The caller's token" in [configuration.md](configuration.md).
- **Breaking:** with the default, a request without an accepted token gets 401. A Configuration whose `tokenRef` names another value stops
  working at the upgrade, until it is changed. `authBridge.callerToken.required: false` keeps the earlier behaviour.
- **Upgrading:** point the `tokenRef` of every Configuration at that Secret. configuration.md has the steps, one of them without a gap.
- **Also:** the auth-bridge passes the caller's `X-Openstack-Request-Id` on to OpenStack.
- **The same bridge as the sibling KOGs:** `clouds.yaml` is re-read while it runs, it waits after Keystone refused the credentials
  (`authBridge.credentialRetrySeconds`), and the readiness probe is `GET /_bridge/ready`. **The pod is now Ready also while Glance
  or the sign-in fails**; `GET /_bridge/auth` and the conditions of the resources show that.
- **Corrected in the auth-bridge:** a path that doesn't begin with `/` is refused with 400. An upload that its caller interrupts is ended. And a refused caller is told that the connection ends (`Connection: close`).
  Otherwise the controller could send its next create on a connection that was being closed. It got no answer then, and the object
  stayed at `CreateOutcomeUnanswerable` for good, also with the right token.
- **Docs and samples** now have the `ImageImportConfiguration` that the `ImageImport` in them names.

## 0.2.0 — native tags on Image

`Image` gains an update verb that sets `tags`, so tags are native Glance tags and drift is restored. Glance
updates only through JSON-Patch (content type `application/openstack-images-v2.1-json-patch`,
`glance/api/v2/images.py` `RequestDeserializer.update`, `stable/2026.1`), so the OAS declares the CR-shaped body
`{tags}` under that media type alone and a `requestTransform` builds `[{"op": "replace", "path": "/tags", ...}]`,
the pattern of the Ironic operator's `BaremetalNode` update. Every other attribute is still change-by-recreate.

- `compareScope: updatable`: only `tags` is compared as drift. Without it `visibility`, `disk_format` and the
  rest, which no update here can fix, would patch the image on every resync.
- **CRD change.** `spec.tags` is now `uniqueItems: true`, so the CRD refuses a CR whose tags repeat an entry
  (it also lets the controller compare tags as a set, which needs **oasgen-provider >= 0.62.0**, #617; the
  README floor was 0.52.0). Glance collapses a duplicate, so the observed set could never equal the list. Every
  other spec and status property and `required` are unchanged (`tests/oasgen-generator/glance_image_spec_test.go`).
- The update verb carries a body anchor (`inBody` from `status.id`): rest-dynamic-controller skips a
  `requestTransform` on an empty body and then sends no Content-Type, which Glance refuses with 415, and the
  update is reached on every spec edit, with or without tags.
- New gate `hack/validate-image-update.py` (CI), and `tests/oasgen-generator/` (run against an oasgen-provider
  checkout, see its README): the generated spec, and the real controller against a stub that follows Glance's
  JSON-Patch semantics.
- Run against a live Glance on 2026-12-26 (OpenStack 2026.1): tags set by the CR are read back from Glance's API; a
  tag removed, added or changed out of band is restored; deleting the CR deletes the image.

## Unreleased — a pre-release channel

`prerelease.yaml` (dispatch only) publishes a commit's chart to GHCR at `X.Y.Z-main.g<sha7>` (`-dev.g<sha7>` off
main), with the stamped CompositionDefinition and examples as a run artifact, so a live test can install a commit
through its CompositionDefinition before any tag exists. It never reaches the Marketplace index: permissions are
exactly `contents: read` and `packages: write`, no reusable workflow, no secret but `GITHUB_TOKEN`.
`hack/release-version.sh` decides the two version shapes and `hack/release-preflight` now refuses a pre-release
version for a tag; `hack/validate-prerelease-channel.py` (CI) checks all of it and mutates the workflow to prove
each check fires. Adapted from openstack-cinder-provider-kog. See `docs/release.md`, "Pre-releases".

## Unreleased — Dependabot keeps the workflow pins current

The repository had no `.github/dependabot.yml`, so the SHA pins of PUBLISHING.md rule 9 never moved: a new
release of `release-oci`, `lint-docs`, `security` or `pinned-uses` needed a hand edit (REPOSITORY.md R6). It
now has the `github-actions` ecosystem, weekly, with the shared workflows grouped by source
(`krateo-charts`, `krateo-platformops`) so one release of a source is one pull request. No other ecosystem
applies: the repository has no `go.mod`, Python requirements, Dockerfile or chart dependencies. This carries
forward the Dependabot part of the closed #12.

## Unreleased — releases reach the helm index (0.1.3)

`appVersion` is now the `CHART_VERSION` placeholder, stamped from the tag like `version`. It was a literal
`"0.1.0"` through 0.1.2, which `app.kubernetes.io/version` then reported on every object (REPOSITORY.md R4).
Both the release's preflight and `lint.yaml` refuse a chart whose `version` or `appVersion` is not the
placeholder. The example Composition named `v0-1-0`, a version no release after 0.1.0 serves; it and the docs
now name `v0-1-3`, and the example-version release hook that neutron has was added here, so a stale example
refuses the release. 0.1.3 changes nothing else: it is the first release through the shared workflow.

The release was its own `release-tag.yaml`, which pushed to GHCR and never called the publisher, so 0.1.1
and 0.1.2 were in GHCR and the Marketplace still listed 0.1.0. It is now a call to the shared `release-oci`,
which pushes, indexes the GHCR bytes in the `blueprints` channel and checks the served index (PUBLISHING.md
rule 1, REPOSITORY.md R5). The CompositionDefinition now ships inside the chart package, which the index
requires (rule 3); the earlier packages did not carry it. `lint.yaml` also runs on pushes to `main`, which the
release's lint check (rule 10) reads. The release-asset publisher and its race test were retired with the
old workflow. `docs/release.md` described a `release-chart.yaml` that no longer existed and is rewritten.

## Unreleased — create reachability rests on evidence, not on a declared 404

Same `hack/validate-findby-identifiers.py` as keystone-kog's. A 404 declared in the OAS is not evidence,
because rest-dynamic-controller decides absence from the wire status. `ImageImport` passes through its
functional `notFoundBody`. `ImageMember` now carries a `kog.openstack.krateo.io/get-absent-evidence`
citation: Glance's member `show` raises `HTTPNotFound` for a non-member. Its OAS 404 stays as
documentation. `hack/README.md` names each declaration's consuming file:line.

## Unreleased — findby gate: reachability, its oasgen floor, the inert findby+create shape

`hack/validate-findby-identifiers.py` is the same script as keystone-kog's. It refuses a findby that a
spec-buildable get makes unreachable, and reports create reachability: `ImageImport` is fine through
its `notFoundBody`, and `ImageMember` through its declared 404. It also states the oasgen-provider
floor its verdicts assume (0.52.0, #421) and reads the repository's minimum from the README, now
stated as `oasgen-provider >= 0.52.0`.

## Unreleased — `ImageMember` fills `status.member`; status-field gate

`ImageMember`'s identifier `member` is not in Glance's member representation. Glance returns
`member_id`, `image_id`, `status`, `created_at`, `updated_at` and `schema`
(`glance/api/v2/image_members.py` `_format_image_member`), so `status.member` was always empty.
Create, observe and Ready were unaffected: the get is addressed from `spec.member`, and an absent key
is not drift. Response fieldMappings on create and get now copy `member_id` to `member`, and keep
`member_id`, which is also a status field. So `status.member` fills in, and `spec.member` is compared
against what Glance returns.

New CI gate `hack/validate-status-fields.py`, ported from neutron-kog. It now models a mapping's
source removal: a status field whose source a fieldMapping moves elsewhere is reported, because the
normalization removes it. main's `ImageMember` fails it, and so does a mapping that drops `member_id`.

## Unreleased — `ImageImport` is observed through the image and fires once

`ImageImport` used a findby on `GET /v2/images` keyed on `image_id`. Glance's image items carry
`id`, so it could never match, and the item schema was `additionalProperties: true`, so nothing
showed it. It worked only through the `202` latching a Pending condition. Per
rest-dynamic-controller 0.80.0's source, that condition reports exists without ever setting
Available, so the CR could not become Ready. And if the latch was lost, the re-import of an active
image was a permanent `409` (issue #14; same class as keystone-kog 0.4.2's role assignment).

It now reads `GET /v2/images/{image_id}`. A `notFoundBody` predicate fires the import only while the
image is `queued`, unlocked, and carries neither of the store-bookkeeping keys Glance writes when an
import flow starts (`os_glance_importing_to_stores`, `os_glance_failed_import`). A failed import
reverts the image to `queued` but keeps those keys, so it is not retried in a loop. Ready means the
import was accepted; `status.status` shows progress. Gated in CI by
`hack/test-image-import-predicate.py`, which covers 8 image states and self-tests that a
status-only predicate would re-fire the failed import, and by `hack/validate-findby-identifiers.py`.

Also: the Glance Kinds are served at `v2-0` (from the OAS `info.version`), not `v1alpha1`; the
docs and samples are corrected.

## 2026-08-11 — Documentation Standard adoption

The repo adopts the Krateo Documentation Standard (OKF): the invariant docs bundle
(`index`, `overview`, `usage`, `configuration`, `api`, `examples`, `release`, `log`,
`llms.txt`), a rewritten `README.md` with the standard six sections, and frontmatter
on the pre-existing `docs/quickstart.md`. The single example is reorganized under
`examples/composition/` with its own `README.md`, and a `lint.yaml` wires the shared
`lint-docs` check. Part of krateo-platformops/installer#52.

## 2026-08-05 — 0.1.0: first release

The blueprint ships whole: a KOG chart emitting three per-resource
`RestDefinition`s (`Image`, `ImageImport`, `ImageMember`) over a hand-crafted
OpenAPI 3.0 subset each, plus the stateless openstacksdk auth-bridge that injects a
fresh auto-refreshing `X-Auth-Token` in front of Glance. Two Glance realities shape
the design:

- **No update verb.** Glance image update is JSON-Patch only, which KOG cannot emit,
  so `Image` carries only create / get / delete — change an image by delete +
  recreate.
- **No binary upload.** `PUT /v2/images/{id}/file` is octet-stream, out of KOG's
  reach; an `Image` creates only `queued` metadata, and `ImageImport`
  (`web-download`) populates it from a URL to reach `active`.
