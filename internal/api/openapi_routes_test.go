package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/maxjb-xyz/reverb/internal/auth"
	"github.com/maxjb-xyz/reverb/internal/events"
	"github.com/maxjb-xyz/reverb/internal/playback"
	"github.com/maxjb-xyz/reverb/internal/registry"
	"github.com/maxjb-xyz/reverb/internal/request"
	"github.com/maxjb-xyz/reverb/internal/store"
)

const apiPrefix = "/api/v1"

// Every route is in the spec, and everything in the spec is a route. The
// comparison covers methods and the names of path parameters.
func TestSpecListsEveryRoute(t *testing.T) {
	routes := map[string]bool{}
	err := chi.Walk(NewServer(Deps{}).router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if path, ok := strings.CutPrefix(route, apiPrefix); ok {
			routes[method+" "+path] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) < 100 {
		t.Fatalf("only %d routes found: the walk is broken", len(routes))
	}
	inSpec := map[string]bool{}
	for _, op := range loadSpec(t).sortedOps() {
		inSpec[op.method+" "+op.path] = true
	}
	for r := range routes {
		if !inSpec[r] {
			t.Errorf("%s is missing from openapi.yaml", r)
		}
	}
	for r := range inSpec {
		if !routes[r] {
			t.Errorf("%s is in openapi.yaml but is not a route", r)
		}
	}
}

// What a client generator relies on.
func TestSpecOperations(t *testing.T) {
	spec := loadSpec(t)
	if spec.doc["openapi"] != "3.0.3" {
		t.Errorf("openapi = %v", spec.doc["openapi"])
	}
	var tags []string
	for _, tag := range spec.doc["tags"].([]any) {
		tags = append(tags, tag.(object)["name"].(string))
	}
	known := auth.AllCapabilities()
	for _, op := range spec.sortedOps() {
		name := op.method + " " + op.path
		if !regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`).MatchString(op.id) {
			t.Errorf("%s: operationId %q is not lowerCamelCase", name, op.id)
		}
		if s, _ := op.raw["summary"].(string); s == "" {
			t.Errorf("%s has no summary", name)
		}
		opTags, _ := op.raw["tags"].([]any)
		if len(opTags) != 1 || !slices.Contains(tags, opTags[0].(string)) {
			t.Errorf("%s: tags = %v, want one from the list at the top", name, opTags)
		}

		inPath := regexp.MustCompile(`\{(\w+)\}`).FindAllStringSubmatch(op.path, -1)
		var want, got []string
		for _, m := range inPath {
			want = append(want, m[1])
		}
		seen := map[string]bool{}
		for _, p := range op.params {
			key := fmt.Sprint(p["in"], " ", p["name"])
			if seen[key] {
				t.Errorf("%s: parameter %s is there twice", name, key)
			}
			seen[key] = true
			if p["schema"] == nil {
				t.Errorf("%s: parameter %s has no schema", name, key)
			}
			if p["in"] == "path" {
				got = append(got, p["name"].(string))
				if p["required"] != true {
					t.Errorf("%s: path parameter %s must be required", name, key)
				}
			}
		}
		if !slices.Equal(want, got) {
			t.Errorf("%s: path parameters = %v, want %v", name, got, want)
		}

		ok := false
		for status := range op.responses {
			ok = ok || status[0] == '2' || status == "101"
		}
		if !ok {
			t.Errorf("%s has no success response", name)
		}
		if _, has := op.responses["401"]; !has && !op.public() {
			t.Errorf("%s needs a session but does not list 401", name)
		}
		if _, has := op.responses["403"]; !has && len(op.capabilities()) > 0 {
			t.Errorf("%s needs a capability but does not list 403", name)
		}
		for _, c := range op.capabilities() {
			if !slices.ContainsFunc(known, func(k auth.Capability) bool { return k.Key == c }) {
				t.Errorf("%s: unknown capability %q", name, c)
			}
		}
	}
}

// References lead somewhere, schemas use only what the validator checks, and
// what is required exists.
func TestSpecSchemas(t *testing.T) {
	spec := loadSpec(t)
	for name := range spec.doc["components"].(object)["schemas"].(object) {
		if !regexp.MustCompile(`^[A-Z][a-zA-Z0-9]*$`).MatchString(name) {
			t.Errorf("schema %q is not UpperCamelCase", name)
		}
	}
	var schema func(at string, v any)
	schema = func(at string, v any) {
		sc, ok := v.(object)
		if !ok {
			return
		}
		for word := range sc {
			if !slices.Contains(schemaWords, word) {
				t.Errorf("%s: the validator does not know %q", at, word)
			}
		}
		if len(sc) > 1 && sc["$ref"] != nil {
			t.Errorf("%s: whatever is next to $ref is ignored", at)
		}
		if _, isBool := sc["nullable"]; isBool && sc["type"] == nil {
			t.Errorf("%s: nullable needs a type", at)
		}
		props, _ := sc["properties"].(object)
		for name, p := range props {
			schema(at+"."+name, p)
		}
		required, _ := sc["required"].([]any)
		for _, r := range required {
			if props[r.(string)] == nil {
				t.Errorf("%s: %v is required but not a property", at, r)
			}
		}
		if sc["type"] == "array" && sc["items"] == nil {
			t.Errorf("%s has no items", at)
		}
		schema(at+"[]", sc["items"])
		schema(at+"{}", sc["additionalProperties"])
		for _, word := range []string{"allOf", "oneOf"} {
			list, _ := sc[word].([]any)
			for i, sub := range list {
				schema(fmt.Sprintf("%s/%s[%d]", at, word, i), sub)
			}
		}
	}
	var walk func(at string, v any)
	walk = func(at string, v any) {
		switch v := v.(type) {
		case object:
			if ref, ok := v["$ref"].(string); ok {
				if _, ok := spec.find(ref); !ok {
					t.Errorf("%s: %s leads nowhere", at, ref)
				}
			}
			for k, sub := range v {
				if k == "schema" {
					schema(at, sub)
				}
				walk(at+"/"+k, sub)
			}
		case []any:
			for i, sub := range v {
				walk(fmt.Sprintf("%s[%d]", at, i), sub)
			}
		}
	}
	walk("", spec.doc)
	for name, sc := range spec.doc["components"].(object)["schemas"].(object) {
		schema(name, sc)
	}
}

// specBareServer has users and settings, and no other service: enough for the
// middleware, and for every handler's "not available" answer.
func specBareServer(t *testing.T) (*Server, *auth.Service) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/bare.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	authSvc, _ := seededAuthToken(t, st)
	return NewServer(Deps{
		Auth: authSvc, Adapters: st.Q(), Requests: request.NewService(st.Q(), events.New(), time.Now),
		Search: registry.NewRegistry("search"), Downloader: registry.NewRegistry("downloader"),
	}), authSvc
}

// anyPath fills in the path parameters.
func (o *specOp) anyPath() string {
	return apiPrefix + regexp.MustCompile(`\{\w+\}`).ReplaceAllString(o.path, "none")
}

func errorIn(rec *httptest.ResponseRecorder) string {
	var body struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Error
}

// The spec is right about who may call what: which routes are public, and which
// capability each of the others asks for.
func TestSpecSaysWhoMayCall(t *testing.T) {
	spec := loadSpec(t)
	srv, authSvc := specBareServer(t)
	ctx := context.Background()

	type caller struct {
		token string
		may   auth.CurrentUser
	}
	callers := map[string]caller{} // by the one capability the role was given
	for _, c := range append(auth.AllCapabilities(), auth.Capability{Key: "none"}) {
		caps := []string{c.Key}
		if c.Key == "none" {
			caps = []string{}
		}
		role, err := authSvc.CreateRole(ctx, "only "+c.Key, caps)
		if err != nil {
			t.Fatal(err)
		}
		id, err := authSvc.CreateUser(ctx, "user "+c.Key, "pw123456", role)
		if err != nil {
			t.Fatal(err)
		}
		tok, err := authSvc.CreateSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		cu, err := authSvc.UserByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		callers[c.Key] = caller{tok, cu}
	}

	for _, op := range spec.sortedOps() {
		body := `{}`
		rec := send(srv, op.method, op.anyPath(), body, func(*http.Request) {})
		if op.public() {
			if rec.Code == http.StatusUnauthorized && op.id != "login" {
				t.Errorf("%s is marked public but asks for a session", op.id)
			}
			continue
		}
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s answers %d without a session. Is it public?", op.id, rec.Code)
		}
		for have, c := range callers {
			rec := send(srv, op.method, op.anyPath(), body, withBearer(c.token))
			refused := rec.Code == http.StatusForbidden && errorIn(rec) == "forbidden"
			caps := op.capabilities()
			want := len(caps) > 0 && !c.may.Has(caps[0])
			if refused != want {
				t.Errorf("%s with only %s: refused = %v (%d %s), but the spec says it needs %v",
					op.id, have, refused, rec.Code, rec.Body, caps)
			}
		}
	}
}

// Whatever a server without its services answers, and whatever unknown ids and
// broken bodies get from one that has them, is in the spec.
func TestSpecListsTheErrors(t *testing.T) {
	spec := loadSpec(t)
	bare, _ := specBareServer(t)
	for name, srv := range map[string]*Server{"bare": bare, "full": newSpecEnv(t).srv} {
		users, err := srv.deps.Auth.ListUsers(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, op := range spec.sortedOps() {
			for _, body := range []string{``, `{}`, `{"broken`, `[]`} {
				tok, err := srv.deps.Auth.CreateSession(context.Background(), users[0].ID)
				if err != nil {
					t.Fatal(err)
				}
				rec := send(srv, op.method, op.anyPath(), body, withBearer(tok))
				for _, problem := range spec.checkResponse(t, op, rec.Code, rec.Header(), rec.Body.Bytes()) {
					t.Errorf("%s on the %s server with body %q: %s", op.id, name, body, problem)
				}
			}
		}
	}
}

// The types the spec gives the event socket are the ones the server sends and
// reads.
func TestSpecListsTheSocketMessages(t *testing.T) {
	server, client := socketMessages(t, loadSpec(t))
	wantServer := append(slices.Clone(wsTopics), playback.MsgSession, playback.MsgActivate, playback.MsgDeactivate, playback.MsgCommand)
	wantClient := []string{playback.MsgHello, playback.MsgState, playback.MsgClaim, playback.MsgCommand, playback.MsgTransfer}
	for _, tc := range []struct {
		dir  string
		spec object
		want []string
	}{{"server", server, wantServer}, {"client", client, wantClient}} {
		var got []string
		for k := range tc.spec {
			got = append(got, k)
		}
		slices.Sort(got)
		slices.Sort(tc.want)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s messages in the spec: %v\nin the code: %v", tc.dir, got, tc.want)
		}
	}
}

func socketMessages(t *testing.T, spec *apiSpec) (server, client object) {
	t.Helper()
	m, ok := spec.ops["connectEvents"].raw["x-websocket-messages"].(object)
	if !ok {
		t.Fatal("no x-websocket-messages on /ws")
	}
	return m["server"].(object), m["client"].(object)
}
