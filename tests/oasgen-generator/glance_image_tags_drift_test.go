package restResources

// LIVES HERE, RUNS THERE. Copy into
//   <oasgen-provider>/go/rest-dynamic-controller/internal/controllers/
// and run (no cluster, no kind):
//   GLANCE_RENDER=<helm template output of this chart> \
//     go test ./internal/controllers/ -run 'TestGlanceImage' -v
// See README.md. Measured at oasgen-provider 1.0.0.
//
// THE QUESTION. Does an Image CR, reconciled by the REAL rest-dynamic-controller handler against a stub that
// implements Glance's JSON-Patch update, detect tag drift, send a PATCH with the right content type and the
// right JSON-Patch body, and leave every other attribute alone?
//
// WHAT IS REAL AND WHAT IS NOT. Real: the RestDefinition and the OpenAPI document, read out of the helm
// render (the bytes that ship), and every line of the controller under test. Stubbed: Glance. The stub
// follows glance/api/v2/images.py at stable/2026.1: PATCH is refused with 415 and an Accept-Patch header unless
// the content type is application/openstack-images-v2.0-json-patch or -v2.1-json-patch
// (RequestDeserializer.update); the body must be a JSON array of operation objects; `replace` on /tags
// sets the whole tag set (ImagesController._do_replace) and the image view returns `list(image.tags)`, a set
// in no stable order. It does not model Keystone, policy or the tag quota. Whether a real Glance answers as the
// stub does is NOT established here.
//
// CONTROLS, each demanding that the verdict move:
//   - the same document with the patch media type replaced by application/json is refused by the strict stub
//     (415), so the content-type assertion can fail;
//   - without `compareScope: updatable` a differing non-tag attribute reads as drift;
//   - without `uniqueItems: true` on the update body a reordered set reads as drift.

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/krateo-platformops/plumbing/kubeutil/event"
	getter "github.com/krateo-platformops/rest-dynamic-controller/internal/tools/definitiongetter"
	"github.com/krateo-platformops/rest-dynamic-controller/internal/tools/hostpolicy"
	"github.com/krateo-platformops/unstructured-runtime/pkg/logging"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	sigsyaml "sigs.k8s.io/yaml"
)

const (
	gtPatchMedia = "application/openstack-images-v2.1-json-patch"
	gtGroup      = "image.openstack.krateo.io"
)

type gtPluralizer struct{}

func (gtPluralizer) GVKtoGVR(gvk schema.GroupVersionKind) (schema.GroupVersionResource, error) {
	return schema.GroupVersionResource{Group: gvk.Group, Version: gvk.Version, Resource: strings.ToLower(gvk.Kind) + "s"}, nil
}

type gtDefinition struct {
	resource getter.Resource
	oas      string
}

func gtLoad(t *testing.T) gtDefinition {
	t.Helper()
	p := os.Getenv("GLANCE_RENDER")
	if p == "" {
		t.Fatal("VOID: GLANCE_RENDER is unset; point it at the output of `helm template` for chart/")
	}
	raw, err := os.ReadFile(p)
	require.NoError(t, err, "VOID")
	var docs []map[string]interface{}
	for _, part := range strings.Split(string(raw), "\n---\n") {
		var d map[string]interface{}
		if err := sigsyaml.Unmarshal([]byte(part), &d); err != nil || len(d) == 0 {
			continue
		}
		docs = append(docs, d)
	}
	for _, d := range docs {
		if d["kind"] != "RestDefinition" {
			continue
		}
		spec, _ := d["spec"].(map[string]interface{})
		res, _ := spec["resource"].(map[string]interface{})
		if res["kind"] != "Image" {
			continue
		}
		b, err := json.Marshal(res)
		require.NoError(t, err)
		var r getter.Resource
		require.NoError(t, json.Unmarshal(b, &r))
		parts := strings.Split(strings.TrimPrefix(spec["oasPath"].(string), "configmap://"), "/")
		for _, c := range docs {
			md, _ := c["metadata"].(map[string]interface{})
			if c["kind"] == "ConfigMap" && md["name"] == parts[1] {
				data, _ := c["data"].(map[string]interface{})
				oas, _ := data[parts[2]].(string)
				require.NotEmpty(t, oas)
				return gtDefinition{resource: r, oas: oas}
			}
		}
	}
	t.Fatal("VOID: no RestDefinition with kind Image in the render")
	return gtDefinition{}
}

type gtRequest struct {
	method, path, contentType, body string
}

type gtGlance struct {
	mu       sync.Mutex
	oas      string
	images   map[string]map[string]interface{}
	requests []gtRequest
	srv      *http.Server
	url      string
}

func gtStart(t *testing.T, oas string) *gtGlance {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	require.NoError(t, err)
	var ip string
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			ip = n.IP.String()
			break
		}
	}
	if ip == "" {
		t.Fatal("VOID: this host has no non-loopback IPv4 address for the stub to listen on (the controller's host policy refuses loopback)")
	}
	l, err := net.Listen("tcp", ip+":0")
	require.NoError(t, err)
	g := &gtGlance{oas: oas, images: map[string]map[string]interface{}{}, url: "http://" + l.Addr().String()}
	g.srv = &http.Server{Handler: http.HandlerFunc(g.serve)}
	go func() { _ = g.srv.Serve(l) }()
	t.Cleanup(func() { _ = g.srv.Close() })
	return g
}

func (g *gtGlance) seed(id string, attrs map[string]interface{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	img := map[string]interface{}{"id": id, "status": "queued"}
	for k, v := range attrs {
		img[k] = v
	}
	g.images[id] = img
}

func (g *gtGlance) tags(id string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.images[id]["tags"].([]string)...)
}

func (g *gtGlance) writes() []gtRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []gtRequest
	for _, r := range g.requests {
		if r.method != http.MethodGet {
			out = append(out, r)
		}
	}
	return out
}

// view is the image as GET returns it: the tags a set, so emitted in REVERSE-sorted order to make sure no
// assertion leans on the order the spec happens to use.
func (g *gtGlance) view(id string) map[string]interface{} {
	out := map[string]interface{}{}
	for k, v := range g.images[id] {
		out[k] = v
	}
	ts := append([]string(nil), g.images[id]["tags"].([]string)...)
	sort.Sort(sort.Reverse(sort.StringSlice(ts)))
	out["tags"] = ts
	return out
}

func (g *gtGlance) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/oas.yaml" {
		_, _ = io.WriteString(w, g.oas)
		return
	}
	body, _ := io.ReadAll(r.Body)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.requests = append(g.requests, gtRequest{r.Method, r.URL.Path, r.Header.Get("Content-Type"), string(body)})

	segs := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(segs) != 3 || segs[0] != "v2" || segs[1] != "images" {
		http.NotFound(w, r)
		return
	}
	id := segs[2]
	if _, ok := g.images[id]; !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodGet:
		_ = json.NewEncoder(w).Encode(g.view(id))
	case http.MethodPatch:
		ct := r.Header.Get("Content-Type")
		if ct != "application/openstack-images-v2.0-json-patch" && ct != gtPatchMedia {
			w.Header().Set("Accept-Patch", "application/openstack-images-v2.0-json-patch, "+gtPatchMedia)
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		var ops []map[string]interface{}
		if err := json.Unmarshal(body, &ops); err != nil {
			w.WriteHeader(http.StatusBadRequest) // "Request body must be a JSON array of operation objects."
			return
		}
		for _, op := range ops {
			if op["op"] != "replace" || op["path"] != "/tags" {
				w.WriteHeader(http.StatusBadRequest) // this stub models only the tags replace
				return
			}
			raw, ok := op["value"].([]interface{})
			if !ok {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			set := map[string]bool{}
			ts := []string{}
			for _, v := range raw {
				s, ok := v.(string)
				if !ok || len(s) > 255 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if !set[s] { // image.tags is a set
					set[s] = true
					ts = append(ts, s)
				}
			}
			g.images[id]["tags"] = ts
		}
		_ = json.NewEncoder(w).Encode(g.view(id))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

type gtInfoGetter struct{ info *getter.Info }

func (g gtInfoGetter) Get(*unstructured.Unstructured) (*getter.Info, error) { return g.info, nil }

type gtHarness struct {
	h   *handler
	dyn *fake.FakeDynamicClient
	gvr schema.GroupVersionResource
	srv *gtGlance
}

func gtNew(t *testing.T, res getter.Resource, oas string) *gtHarness {
	t.Helper()
	srv := gtStart(t, oas)
	info := &getter.Info{URL: srv.url + "/oas.yaml", ServerURL: srv.url, Resource: res}
	gvk := schema.GroupVersionKind{Group: gtGroup, Version: "v2-0", Kind: "Image"}
	gvr, _ := gtPluralizer{}.GVKtoGVR(gvk)
	dyn := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{gvr: "ImageList"})
	return &gtHarness{
		h: &handler{
			pluralizer:        gtPluralizer{},
			logger:            logging.NewNopLogger(),
			dynamicClient:     dyn,
			swaggerInfoGetter: gtInfoGetter{info: info},
			eventRecorder:     event.NewNopRecorder(),
			hostPolicyCfg:     hostpolicy.Config{AllowAnyHost: true},
		},
		dyn: dyn, gvr: gvr, srv: srv,
	}
}

// cr creates an Image CR whose status.id is already set, as it is after the first observe.
func (n *gtHarness) cr(t *testing.T, id string, spec map[string]interface{}) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": gtGroup + "/v2-0",
		"kind":       "Image",
		"metadata":   map[string]interface{}{"name": "img-" + id, "namespace": "default", "generation": int64(1)},
		"spec":       spec,
		"status":     map[string]interface{}{"id": id},
	}}
	_, err := n.dyn.Resource(n.gvr).Namespace("default").Create(context.Background(), u, metav1.CreateOptions{})
	require.NoError(t, err)
	got, err := n.dyn.Resource(n.gvr).Namespace("default").Get(context.Background(), u.GetName(), metav1.GetOptions{})
	require.NoError(t, err)
	return got
}

func gtTags(v ...string) []interface{} {
	out := make([]interface{}, len(v))
	for i, s := range v {
		out[i] = s
	}
	return out
}

func gtSpec(tags []interface{}) map[string]interface{} {
	s := map[string]interface{}{"name": "cirros", "disk_format": "qcow2", "container_format": "bare"}
	if tags != nil {
		s["tags"] = tags
	}
	return s
}

func gtObserve(t *testing.T, n *gtHarness, mg *unstructured.Unstructured) (bool, bool) {
	t.Helper()
	obs, err := n.h.Observe(context.Background(), mg)
	require.NoError(t, err)
	return obs.ResourceExists, obs.ResourceUpToDate
}

func gtSorted(v []string) []string { o := append([]string(nil), v...); sort.Strings(o); return o }

func gtOps(t *testing.T, body string) []map[string]interface{} {
	t.Helper()
	var ops []map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(body), &ops), "the PATCH body must be a JSON array: %s", body)
	return ops
}

func TestGlanceImageTagsReorderedSetIsNotDrift(t *testing.T) {
	def := gtLoad(t)
	n := gtNew(t, def.resource, def.oas)
	n.srv.seed("i1", map[string]interface{}{"tags": []string{"a=1", "b=2", "c=3"}})
	mg := n.cr(t, "i1", gtSpec(gtTags("b=2", "c=3", "a=1")))
	exists, upToDate := gtObserve(t, n, mg)
	require.True(t, exists)
	require.True(t, upToDate, "the same set in another order must not be drift")
	require.Empty(t, n.srv.writes())
}

// CONTROL: positionally compared, the same two sets differ.
func TestGlanceImageTagsControlWithoutUniqueItemsReorderIsDrift(t *testing.T) {
	def := gtLoad(t)
	// Only the UPDATE body's declaration is read for the comparison, so strip it from the patch schema.
	i := strings.Index(def.oas, "    ImageUpdate:")
	require.Positive(t, i, "CONTROL VOID: no ImageUpdate schema")
	j := strings.Index(def.oas[i:], "    Image:")
	block := def.oas[i : i+j]
	mutated := def.oas[:i] + strings.ReplaceAll(block, "uniqueItems: true", "") + def.oas[i+j:]
	require.NotEqual(t, def.oas, mutated, "CONTROL VOID: no uniqueItems in the update body")
	n := gtNew(t, def.resource, mutated)
	n.srv.seed("i1", map[string]interface{}{"tags": []string{"a=1", "b=2", "c=3"}})
	mg := n.cr(t, "i1", gtSpec(gtTags("b=2", "c=3", "a=1")))
	_, upToDate := gtObserve(t, n, mg)
	require.False(t, upToDate, "CONTROL: without uniqueItems on the update body a reordered set must read as drift")
}

func TestGlanceImageTagsDriftIsDetectedAndRestored(t *testing.T) {
	spec := []string{"env=prod", "team=blue"}
	cases := []struct {
		name   string
		remote []string
	}{
		{"a tag was added out of band", []string{"env=prod", "team=blue", "owner=x"}},
		{"a tag was removed", []string{"env=prod"}},
		{"a value was changed", []string{"env=dev", "team=blue"}},
		{"the set was emptied", []string{}},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			def := gtLoad(t)
			n := gtNew(t, def.resource, def.oas)
			n.srv.seed("i1", map[string]interface{}{"tags": c.remote})
			mg := n.cr(t, "i1", gtSpec(gtTags(spec...)))

			exists, upToDate := gtObserve(t, n, mg)
			require.True(t, exists)
			require.False(t, upToDate, "remote %v differs from %v", c.remote, spec)

			require.NoError(t, n.h.Update(context.Background(), mg))
			w := n.srv.writes()
			require.Len(t, w, 1, "%+v", w)
			require.Equal(t, http.MethodPatch, w[0].method)
			require.Equal(t, "/v2/images/i1", w[0].path)
			require.Equal(t, gtPatchMedia, w[0].contentType, "Glance answers 415 to any other content type")
			ops := gtOps(t, w[0].body)
			require.Len(t, ops, 1)
			require.Equal(t, "replace", ops[0]["op"])
			require.Equal(t, "/tags", ops[0]["path"])
			var got []string
			for _, v := range ops[0]["value"].([]interface{}) {
				got = append(got, v.(string))
			}
			require.Equal(t, gtSorted(spec), gtSorted(got))
			require.Equal(t, gtSorted(spec), gtSorted(n.srv.tags("i1")))

			exists, upToDate = gtObserve(t, n, mg)
			require.True(t, exists && upToDate, "converged after the update")
		})
	}
}

// A declared EMPTY list is an opinion: the set is cleared, with `replace /tags []`.
func TestGlanceImageTagsDeclaredEmptyClearsTheSet(t *testing.T) {
	def := gtLoad(t)
	n := gtNew(t, def.resource, def.oas)
	n.srv.seed("i1", map[string]interface{}{"tags": []string{"env=prod"}})
	mg := n.cr(t, "i1", gtSpec(gtTags()))
	_, upToDate := gtObserve(t, n, mg)
	require.False(t, upToDate)
	require.NoError(t, n.h.Update(context.Background(), mg))
	require.Empty(t, n.srv.tags("i1"))
	ops := gtOps(t, n.srv.writes()[0].body)
	require.Equal(t, []interface{}{}, ops[0]["value"])
}

// Attributes the update cannot carry are not drift, and a spec with NO tags expresses no opinion on them.
func TestGlanceImageOtherAttributesAreNotDriftAndNoTagsMeansNoOpinion(t *testing.T) {
	def := gtLoad(t)
	n := gtNew(t, def.resource, def.oas)
	// Glance reports a different disk_format, visibility and name than the CR declares.
	n.srv.seed("i1", map[string]interface{}{"tags": []string{"x=1"}, "disk_format": "raw", "visibility": "shared", "name": "other"})
	mg := n.cr(t, "i1", gtSpec(nil))
	exists, upToDate := gtObserve(t, n, mg)
	require.True(t, exists)
	require.True(t, upToDate, "disk_format, visibility and name cannot be changed by the update, so they are not drift")
	require.Empty(t, n.srv.writes())
}

// CONTROL: without compareScope: updatable the same image reads as drifted -- and the update, which cannot
// fix it, would fire on every resync.
func TestGlanceImageControlWithoutCompareScopeOtherAttributesAreDrift(t *testing.T) {
	def := gtLoad(t)
	res := def.resource
	require.Equal(t, "updatable", res.CompareScope, "CONTROL VOID: the shipped definition declares no compareScope: updatable")
	res.CompareScope = ""
	n := gtNew(t, res, def.oas)
	n.srv.seed("i1", map[string]interface{}{"tags": []string{"x=1"}, "disk_format": "raw"})
	mg := n.cr(t, "i1", gtSpec(nil))
	_, upToDate := gtObserve(t, n, mg)
	require.False(t, upToDate, "CONTROL: fullSpec compares disk_format, which no PATCH here can fix")
}

// An update reached without a drift observation (a spec edit) while the spec carries no tags must not send
// `replace /tags null`: it sends an empty patch, which Glance accepts as a no-op.
func TestGlanceImageUpdateWithoutTagsSendsAnEmptyPatch(t *testing.T) {
	def := gtLoad(t)
	n := gtNew(t, def.resource, def.oas)
	n.srv.seed("i1", map[string]interface{}{"tags": []string{"x=1"}})
	mg := n.cr(t, "i1", gtSpec(nil))
	require.NoError(t, n.h.Update(context.Background(), mg))
	w := n.srv.writes()
	require.Len(t, w, 1, "the update must reach Glance, with a body: %+v", w)
	require.Equal(t, gtPatchMedia, w[0].contentType)
	require.Equal(t, "[]", strings.TrimSpace(w[0].body), "an empty patch, never `replace /tags null`")
	require.Equal(t, []string{"x=1"}, n.srv.tags("i1"), "the remote tags are untouched")
}

// CONTROL: without the anchor the assembled body is empty, rest-dynamic-controller skips the requestTransform,
// and the PATCH leaves with no body and no Content-Type -- which Glance answers with 415.
func TestGlanceImageControlWithoutTheAnchorAnEmptyBodyIsRefused(t *testing.T) {
	def := gtLoad(t)
	res := def.resource
	res.VerbsDescription = append([]getter.VerbsDescription(nil), def.resource.VerbsDescription...)
	removed := false
	for i := range res.VerbsDescription {
		v := &res.VerbsDescription[i]
		if v.Action != "update" {
			continue
		}
		var keep []getter.FieldMappingItem
		for _, m := range v.FieldMapping {
			if m.InBody != "" {
				removed = true
				continue
			}
			keep = append(keep, m)
		}
		v.FieldMapping = keep
	}
	require.True(t, removed, "CONTROL VOID: the update verb declares no inBody anchor to remove")
	n := gtNew(t, res, def.oas)
	n.srv.seed("i1", map[string]interface{}{"tags": []string{"x=1"}})
	mg := n.cr(t, "i1", gtSpec(nil))
	err := n.h.Update(context.Background(), mg)
	require.Error(t, err, "CONTROL: an empty body is refused by a strict Glance")
	require.Contains(t, err.Error(), "415")
}

// CONTROL for the content-type assertion: declare the media type as application/json and the strict stub
// refuses the update with 415, so the assertion above can fail.
func TestGlanceImageControlWithJSONMediaTypeIsRefused(t *testing.T) {
	def := gtLoad(t)
	mutated := strings.Replace(def.oas, gtPatchMedia+":", "application/json:", 1)
	require.NotEqual(t, def.oas, mutated, "CONTROL VOID: the OAS does not declare the patch media type")
	n := gtNew(t, def.resource, mutated)
	n.srv.seed("i1", map[string]interface{}{"tags": []string{}})
	mg := n.cr(t, "i1", gtSpec(gtTags("env=prod")))
	err := n.h.Update(context.Background(), mg)
	require.Error(t, err, "CONTROL: a strict Glance answers 415 to application/json")
	require.Contains(t, err.Error(), "415")
	require.Equal(t, "application/json", n.srv.writes()[0].contentType)
}
