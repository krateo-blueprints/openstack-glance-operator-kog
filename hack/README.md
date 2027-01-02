# hack/

CI gates and helpers. `.github/workflows/lint.yaml` runs the gating ones on every pull request.

## validate-image-update.py

`Image`'s update sets tags through a JSON-Patch, and six declarations hold it together, none of which a render,
a CRD or an install notices losing: the patch media type declared **alone** on the PATCH operation (the
controller labels the request with it, and Glance answers 415 to anything else), `uniqueItems: true` on the
update body's tags (compared as a set, oasgen-provider >= 0.62.0), a `requestTransform` that builds the
`replace /tags` array and handles a spec without tags, an `inBody` anchor from `status.id` (the controller skips
a requestTransform on an empty body and then sends no Content-Type), the `{id}` mapping, and
`compareScope: updatable`. It self-tests with one mutation per rule, each of which it must refuse, and fails when
no Image definition is rendered. The behaviour itself is measured in `tests/oasgen-generator/`.

## validate-findby-identifiers.py

This gate refuses a findby that cannot match or cannot run. It also reports, for every kind with a
create and a get addressable from required spec fields, whether that get can tell
"not yet created" from "created". If it can't, the create never runs. Its assumptions are in the
script's docstring; the repository's minimum oasgen-provider is read from the top-level README.

A declaration counts as evidence only when rest-dynamic-controller **acts** on it. Each one, with the
code that consumes it (oasgen-provider tag 0.80.0, `go/rest-dynamic-controller` unless noted; the
standalone rest-dynamic-controller repository stops at 0.20.0):

| Declaration on the get verb | Verdict | Consumed at |
|---|---|---|
| `notFoundBody` | passes (functional) | `internal/controllers/restResources.go:663`, helpers `existence.go:139-150`; declared in oasgen-provider `apis/restdefinitions/v1alpha1/types.go:777` |
| `notFoundCodes` | passes (functional) | `internal/tools/client/restclient.go:371-376`, which remaps to a not-found error; declared in `types.go:764` |
| a `404` in the OAS responses | **not evidence** | absence comes from the wire status, `internal/tools/client/validators.go:148-150`. Declared responses only build the 2xx success set (`clienttools.go:75-88`, `restclient.go:389,399`) |
| `tolerateCodes` with 404 | **WARNING** | `restclient.go:381-383` turns it into an empty success, read as exists and up to date (`restResources.go:681-700`), so a deletion is masked |
| annotation `kog.openstack.krateo.io/get-absent-evidence` | passes as **asserted, with evidence**; an empty value is refused | the gate itself, which reads the vendor citation you write there |

### What the evidence annotation is, and is not

`get-absent-evidence` is **an author's citation**. The gate checks that it is present and well formed,
never that it is true, and it can go stale when the vendor refactors. So:
- **Name the tag** the citation was read at, such as `keystone stable/2026.1 keystone/api/projects.py
  L396-417`, so it can be re-checked. A value with no tag-shaped token (a `stable/<series>`, a version
  like `2026.1` or `29.1.1`, or a commit hash) is refused.
- **Re-verification is a periodic human or scheduled task**, never a network fetch inside the gate. A
  gate that fetched vendor source would fail closed on a network blip, and pass on a 404 page.

### The oasgen-provider minimum: one floor, optional exclusions

The top-level README holds exactly one declaration:

    oasgen-provider >= X.Y.Z [except A.B.C, D.E.F]

- **The floor is a floor:** any version at or above it is supported, never an equality, so a repository
  pinned to exactly one version keeps being screened when its pin moves. The floor must be at least
  0.52.0 (oasgen-provider #421), the version the reachability verdicts assume.
- **`except` lists versions inside the range that are known broken for this repository.** For example,
  nova-kog's apiKey documents break on 0.53.0 and 0.54.0, so its honest declaration is
  `oasgen-provider >= 0.52.0 except 0.53.0, 0.54.0`. The exclusions don't change the reachability
  verdicts, since every allowed version is still at least 0.52.0. The gate prints them.
- **Refused:** no declaration, more than one, a floor below 0.52.0, an exclusion at or below the floor
  (it excludes nothing), and a duplicate exclusion.

## Other gates

- `validate-caller-token.py`: the caller's token is required unless an explicit `false` switches it off, its Secret is made without a value
  in the render, by a Job that may only create. Plants its own faults.
- `test-auth-bridge.py`: the auth-bridge against a fake Keystone: rotated credentials, the readiness probe, the caller's token,
  paths and bodies no controller sends.
- `validate-status-fields.py`: every identifier and additionalStatusField resolves in its observe response.
- `test-image-import-predicate.py`: ImageImport's notFoundBody against every image state Glance leaves.
