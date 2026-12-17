#!/usr/bin/env python3
"""Fail if the Image update verb would send a request Glance refuses, or would loop.

WHY THIS EXISTS. Image's update sets tags through a JSON-Patch, and four declarations hold it together. Losing
any one of them does not fail a render, a CRD or an install; it changes what reaches Glance.

  * The PATCH media type is declared ALONE on the operation. rest-dynamic-controller labels the request with
    the declared media type, and Glance answers 415 to anything but
    application/openstack-images-v2.0-json-patch or -v2.1-json-patch (glance/api/v2/images.py
    RequestDeserializer.update). Declare application/json as well and the controller prefers it.
  * A requestTransform that builds the one-op patch array from the CR-shaped body.
  * A body anchor (an inBody mapping from status.id). rest-dynamic-controller skips a requestTransform when
    the assembled body is empty, then sends no body and no Content-Type, and Glance answers 415. The update
    is reached on every spec edit, so an image whose spec carries no tags would fail on each edit.
  * compareScope: updatable, so that only the field the update can carry (tags) is drift. Without it every
    other attribute Glance reports differently (visibility, disk_format, ...) is a difference no PATCH can
    fix, and the update fires on every resync.
  * uniqueItems: true on the update body's tags: the controller then compares the array as a set, so the
    order Glance returns (the image's tags are a set) is not drift.

It self-tests first, one mutation per rule, each of which must be refused, and the unmutated copy must be
accepted. Exit 1 on a violation, a failed self-test, or when no Image RestDefinition was rendered.
"""
import copy
import subprocess
import sys

import yaml

PATCH_MEDIA = "application/openstack-images-v2.1-json-patch"


def render(chart):
    proc = subprocess.run(
        ["helm", "template", "release", chart, "--namespace", "krateo-system"],
        capture_output=True, text=True,
    )
    if proc.returncode != 0:
        sys.stderr.write(proc.stderr)
        raise SystemExit("FAIL: helm template %s failed -- nothing was checked" % chart)
    return [d for d in yaml.safe_load_all(proc.stdout) if d]


def resolve_ref(doc, node):
    n = 0
    while isinstance(node, dict) and "$ref" in node:
        n += 1
        if n > 32:
            raise ValueError("$ref chain too deep")
        cur = doc
        for seg in node["$ref"][2:].split("/"):
            cur = cur[seg]
        node = cur
    return node


def check(rd, doc):
    out = []
    res = rd["spec"]["resource"]
    verbs = {v["action"]: v for v in res.get("verbsDescription", [])}
    upd = verbs.get("update")
    if not upd:
        return ["no update verb"]
    if upd.get("method") != "PATCH":
        out.append("update is %s, not PATCH" % upd.get("method"))

    op = (doc.get("paths", {}).get(upd["path"], {}) or {}).get("patch")
    content = ((op or {}).get("requestBody") or {}).get("content") or {}
    if list(content) != [PATCH_MEDIA]:
        out.append("the PATCH operation must declare %s ALONE as its request media type, got %s" % (PATCH_MEDIA, list(content)))
    schema = resolve_ref(doc, (content.get(PATCH_MEDIA) or {}).get("schema") or {})
    tags = resolve_ref(doc, ((schema.get("properties") or {}).get("tags")) or {})
    if tags.get("type") != "array":
        out.append("the update body declares no `tags` array")
    elif tags.get("uniqueItems") is not True:
        out.append("update body `tags` lacks uniqueItems: true (compared positionally; Glance's unordered set reads as drift)")

    rt = (upd.get("requestTransform") or {}).get("inline", "")
    if "replace" not in rt or "/tags" not in rt:
        out.append("update has no requestTransform building a `replace /tags` patch")
    if "null" not in rt:
        out.append("the requestTransform does not handle a spec without tags (replace /tags null is a 400)")

    maps = (upd.get("fieldMapping") or []) + (upd.get("requestFieldMapping") or [])
    if not any(m.get("inBody") and m.get("inCustomResource") == "status.id" for m in maps):
        out.append("no inBody anchor from status.id: an update with no tags sends an empty body and no Content-Type (415)")
    if not any(m.get("inPath") == "id" and m.get("inCustomResource") == "status.id" for m in maps):
        out.append("the update does not map {id} from status.id")
    if res.get("compareScope") != "updatable":
        out.append("compareScope is not updatable: attributes the update cannot carry would be drift on every resync")
    return out


def load(chart):
    docs = render(chart)
    cms = {d["metadata"]["name"]: d for d in docs if d.get("kind") == "ConfigMap"}
    found = []
    for d in docs:
        if d.get("kind") == "RestDefinition" and d["spec"]["resource"]["kind"] == "Image":
            _, _, rest = d["spec"]["oasPath"].partition("configmap://")
            _, name, key = rest.split("/")
            found.append((d, yaml.safe_load(cms[name]["data"][key])))
    return found


def selftest(rd, doc):
    if check(rd, doc):
        return ["the pristine definition was refused: %s" % check(rd, doc)]
    problems = []

    def mutate(label, fn):
        r, d = copy.deepcopy(rd), copy.deepcopy(doc)
        fn(r, d)
        if not check(r, d):
            problems.append("the check accepted a definition with %s" % label)

    def upd(r):
        return next(v for v in r["spec"]["resource"]["verbsDescription"] if v["action"] == "update")

    def add_json(r, d):
        c = d["paths"]["/v2/images/{id}"]["patch"]["requestBody"]["content"]
        c["application/json"] = c[PATCH_MEDIA]

    def wrong_media(r, d):
        c = d["paths"]["/v2/images/{id}"]["patch"]["requestBody"]["content"]
        d["paths"]["/v2/images/{id}"]["patch"]["requestBody"]["content"] = {"application/json": c[PATCH_MEDIA]}

    def no_unique(r, d):
        d["components"]["schemas"]["ImageUpdate"]["properties"]["tags"].pop("uniqueItems")

    def no_transform(r, d):
        upd(r).pop("requestTransform")

    def no_anchor(r, d):
        upd(r)["fieldMapping"] = [m for m in upd(r)["fieldMapping"] if not m.get("inBody")]

    def no_scope(r, d):
        r["spec"]["resource"].pop("compareScope")

    mutate("application/json declared next to the patch type", add_json)
    mutate("application/json as the only media type", wrong_media)
    mutate("uniqueItems removed from the update body", no_unique)
    mutate("the requestTransform removed", no_transform)
    mutate("the body anchor removed", no_anchor)
    mutate("compareScope removed", no_scope)
    return problems


def main(chart):
    found = load(chart)
    if not found:
        print("FAIL: no Image RestDefinition was rendered -- nothing was checked")
        return 1
    st = selftest(*found[0])
    if st:
        for p in st:
            print("FAIL self-test: " + p)
        return 1
    bad = 0
    for rd, doc in found:
        v = check(rd, doc)
        for m in v:
            bad += 1
            print("FAIL Image: " + m)
        if not v:
            print("ok    Image update")
    print("checked %d Image definition(s); self-test passed (6 mutations refused, pristine accepted)" % len(found))
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1] if len(sys.argv) > 1 else "chart"))
