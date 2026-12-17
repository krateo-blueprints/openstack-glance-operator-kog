# Generator and controller measurements: no cluster required

Go test files that run **inside an oasgen-provider checkout**, because the packages they exercise are
`internal/`. Both read the chart's own rendered output, so they test the bytes that ship, not a transcription.

| File | Copy into | Question |
|------|-----------|----------|
| `glance_image_spec_test.go` | `go/oasgen-provider/internal/tools/oas2jsonschema/` | What does the update verb change in the generated `Image` CRD schema? (`spec.tags` becomes a `uniqueItems` array; every other spec and status property, and `required`, is unchanged.) |
| `glance_image_tags_drift_test.go` | `go/rest-dynamic-controller/internal/controllers/` | Does the real controller detect tag drift on an `Image`, send `PATCH` with the JSON-Patch content type and a `replace /tags` body, and leave every other attribute alone? |

## Run

```sh
git clone https://github.com/krateo-platformops/oasgen-provider.git /tmp/ogp
cd /tmp/ogp && git worktree add --detach /tmp/ogp-1.0.0 1.0.0

# the chart's render (CHART_VERSION is a placeholder the release stamps)
cp -r chart /tmp/chart && sed -i "s/CHART_VERSION/0.0.0-ci/g" /tmp/chart/Chart.yaml
helm template t /tmp/chart > /tmp/render.yaml

cp tests/oasgen-generator/glance_image_spec_test.go       /tmp/ogp-1.0.0/go/oasgen-provider/internal/tools/oas2jsonschema/
cp tests/oasgen-generator/glance_image_tags_drift_test.go /tmp/ogp-1.0.0/go/rest-dynamic-controller/internal/controllers/
export GLANCE_RENDER=/tmp/render.yaml
(cd /tmp/ogp-1.0.0/go/oasgen-provider && go test ./internal/tools/oas2jsonschema/ -run TestGlanceImageSpec -v)
(cd /tmp/ogp-1.0.0/go/rest-dynamic-controller && go test ./internal/controllers/ -run TestGlanceImage -v)
```

An unset `GLANCE_RENDER` fails the test as VOID; it never passes on no input.

## What the stub is, and is not

The drift test replaces Glance with a small HTTP stub that follows `glance/api/v2/images.py` at `stable/2026.1`:
`PATCH` is refused with 415 unless the content type is one of the two JSON-Patch types, the body must be a JSON
array, `replace /tags` sets the whole set, and `GET` returns the tags in reverse-sorted order, as a set has no
stable one. It listens on a non-loopback address, because the controller's host policy refuses loopback
unconditionally. It does not model Keystone, Glance policy, the tag quota or the auth-bridge, and whether a real
Glance answers as the stub does is not established here.

## Controls

Each arm that asserts a behaviour has a sibling that removes the one declaration responsible and demands the
verdict move: without `uniqueItems` a reordered set reads as drift; without `compareScope: updatable` a
differing `disk_format` reads as drift; with `application/json` declared, the strict stub answers 415; without
the body anchor an update on a spec with no tags is refused with 415; with `uniqueItems` removed from the create
body the generated `spec.tags` loses it.
