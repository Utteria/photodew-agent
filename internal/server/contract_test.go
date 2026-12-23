// SPDX-License-Identifier: MIT
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Utteria/photodew-agent/internal/assets"
	"github.com/Utteria/photodew-agent/internal/fonts"
	"github.com/Utteria/photodew-agent/internal/models"
	"github.com/Utteria/photodew-agent/internal/workspace"
)

// loadContractSchema reads and parses a JSON Schema file from spec/contract-v1/.
func loadContractSchema(t *testing.T, name string) map[string]any {
	t.Helper()
	p := filepath.Join("..", "..", "spec", "contract-v1", name)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read contract schema %s: %v", p, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse contract schema %s: %v", p, err)
	}
	return doc
}

// validateAgainstDef validates a decoded JSON value against a named definition in schema["$defs"]
// using stdlib only (zero external dependencies).
func validateAgainstDef(root map[string]any, defName string, val any) error {
	defs, ok := root["$defs"].(map[string]any)
	if !ok {
		return fmt.Errorf("schema missing $defs")
	}
	def, ok := defs[defName].(map[string]any)
	if !ok {
		return fmt.Errorf("schema missing $defs.%s", defName)
	}
	return validateNode(root, def, val, defName)
}

func validateNode(root, schema map[string]any, val any, path string) error {
	if ref, ok := schema["$ref"].(string); ok {
		const prefix = "#/$defs/"
		if !strings.HasPrefix(ref, prefix) {
			return fmt.Errorf("%s: unsupported $ref %q", path, ref)
		}
		target := strings.TrimPrefix(ref, prefix)
		defs := root["$defs"].(map[string]any)
		sub, ok := defs[target].(map[string]any)
		if !ok {
			return fmt.Errorf("%s: unresolved $ref %q", path, ref)
		}
		return validateNode(root, sub, val, path)
	}

	if oneOf, ok := schema["oneOf"].([]any); ok {
		matched := 0
		var errs []string
		for i, branch := range oneOf {
			bm, ok := branch.(map[string]any)
			if !ok {
				continue
			}
			if err := validateNode(root, bm, val, fmt.Sprintf("%s.oneOf[%d]", path, i)); err == nil {
				matched++
			} else {
				errs = append(errs, err.Error())
			}
		}
		if matched != 1 {
			return fmt.Errorf("%s: expected exactly 1 oneOf match, got %d (%s)", path, matched, strings.Join(errs, "; "))
		}
	}

	if wantConst, hasConst := schema["const"]; hasConst {
		if !jsonEqual(val, wantConst) {
			return fmt.Errorf("%s: got %#v, want const %#v", path, val, wantConst)
		}
	}

	if enumRaw, hasEnum := schema["enum"].([]any); hasEnum {
		found := false
		for _, item := range enumRaw {
			if jsonEqual(val, item) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%s: value %#v not in enum %v", path, val, enumRaw)
		}
	}

	if typRaw, hasType := schema["type"]; hasType {
		if !matchesType(typRaw, val) {
			return fmt.Errorf("%s: value %#v does not match type %v", path, val, typRaw)
		}
	}

	switch v := val.(type) {
	case string:
		if minL, ok := schema["minLength"].(float64); ok && len(v) < int(minL) {
			return fmt.Errorf("%s: string %q shorter than minLength %d", path, v, int(minL))
		}
		if maxL, ok := schema["maxLength"].(float64); ok && len(v) > int(maxL) {
			return fmt.Errorf("%s: string length %d exceeds maxLength %d", path, len(v), int(maxL))
		}
		if pat, ok := schema["pattern"].(string); ok {
			re, err := regexp.Compile(pat)
			if err != nil {
				return fmt.Errorf("%s: invalid regex %q: %v", path, pat, err)
			}
			if !re.MatchString(v) {
				return fmt.Errorf("%s: string %q does not match pattern %q", path, v, pat)
			}
		}
	case float64:
		if minV, ok := schema["minimum"].(float64); ok && v < minV {
			return fmt.Errorf("%s: value %v < minimum %v", path, v, minV)
		}
		if maxV, ok := schema["maximum"].(float64); ok && v > maxV {
			return fmt.Errorf("%s: value %v > maximum %v", path, v, maxV)
		}
	case []any:
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for i, elem := range v {
				if err := validateNode(root, itemSchema, elem, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	case map[string]any:
		if reqRaw, ok := schema["required"].([]any); ok {
			for _, r := range reqRaw {
				key := r.(string)
				if _, exists := v[key]; !exists {
					return fmt.Errorf("%s: missing required property %q", path, key)
				}
			}
		}
		props, _ := schema["properties"].(map[string]any)
		disallowExtra := false
		if ap, ok := schema["additionalProperties"].(bool); ok && !ap {
			disallowExtra = true
		}
		for k, fv := range v {
			propSchema, known := props[k].(map[string]any)
			if !known {
				if disallowExtra {
					return fmt.Errorf("%s: unexpected additional property %q", path, k)
				}
				continue
			}
			if err := validateNode(root, propSchema, fv, path+"."+k); err != nil {
				return err
			}
		}
	}
	return nil
}

func matchesType(typRaw any, val any) bool {
	switch t := typRaw.(type) {
	case string:
		return matchesSingleType(t, val)
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && matchesSingleType(s, val) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func matchesSingleType(typ string, val any) bool {
	switch typ {
	case "null":
		return val == nil
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "number":
		_, ok := val.(float64)
		return ok
	case "integer":
		f, ok := val.(float64)
		return ok && math.Trunc(f) == f
	case "array":
		_, ok := val.([]any)
		return ok
	case "object":
		_, ok := val.(map[string]any)
		return ok
	default:
		return false
	}
}

func jsonEqual(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return bytes.Equal(ab, bb)
}

func decodeJSONValue(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("invalid JSON (%v): %s", err, string(raw))
	}
	return v
}

func TestContractSchemasStructureAndQ1Capabilities(t *testing.T) {
	agentSchema := loadContractSchema(t, "agent-rpc-v1.schema.json")
	if agentSchema["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatalf("unexpected agent schema $schema: %v", agentSchema["$schema"])
	}
	if agentSchema["x-spdx-license-identifier"] != "MIT" {
		t.Fatalf("expected MIT license identifier on agent schema")
	}

	versioning, ok := agentSchema["x-versioning"].(map[string]any)
	if !ok {
		t.Fatal("agent schema missing x-versioning")
	}
	if int(versioning["protocolVersion"].(float64)) != ProtocolVersion {
		t.Fatalf("schema protocolVersion=%v, server=%d", versioning["protocolVersion"], ProtocolVersion)
	}
	if versioning["agentVersion"] != AgentVersion {
		t.Fatalf("schema agentVersion=%v, server=%s", versioning["agentVersion"], AgentVersion)
	}

	// Verify Go Agent v0.7.5 advertises only its exact 6 implemented capabilities
	wantCaps := []string{"fonts", "icc", "assets", "workspace", "models", "ml"}
	gotCapsRaw := versioning["advertisedCapabilities"].([]any)
	if len(gotCapsRaw) != len(wantCaps) {
		t.Fatalf("advertisedCapabilities=%v, want %v", gotCapsRaw, wantCaps)
	}
	for i, c := range gotCapsRaw {
		s := c.(string)
		if s != wantCaps[i] {
			t.Fatalf("advertisedCapabilities[%d]=%q, want %q", i, s, wantCaps[i])
		}
	}

	// Verify extension-handoff-v1.schema.json structure & key invariants
	extSchema := loadContractSchema(t, "extension-handoff-v1.schema.json")
	if extSchema["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatalf("unexpected extension schema $schema: %v", extSchema["$schema"])
	}
	if extSchema["x-spdx-license-identifier"] != "MIT" {
		t.Fatalf("expected MIT license identifier on extension schema")
	}
	extMeta, ok := extSchema["x-contract"].(map[string]any)
	if !ok {
		t.Fatal("extension schema missing x-contract")
	}
	if int(extMeta["maxHandoffBytes"].(float64)) != 8*1024*1024 {
		t.Fatalf("expected 8 MiB maxHandoffBytes, got %v", extMeta["maxHandoffBytes"])
	}

	// Validate golden Extension v0.2.0 handoff messages against extension-handoff-v1.schema.json
	goldenExt := []struct {
		def string
		raw string
	}{
		{"OpenImageMessage", `{"type":"photodew:open-image","version":1,"handoffId":"handoff_12345678","filename":"shot.png","mimeType":"image/png","bytes":[137,80,78,71]}`},
		{"OpenImageMessage", `{"type":"photodew:open-image","version":1,"handoffId":"handoff_12345678","filename":"shot.png","mimeType":"image/png","bytes":[137,80,78,71],"resized":true,"originalWidth":4000,"originalHeight":3000}`},
		{"OpenImageAckMessage", `{"type":"photodew:open-image-ack","handoffId":"handoff_12345678"}`},
		{"ConsumeHandoffRequest", `{"type":"photodew:consume-handoff","handoffId":"handoff_12345678"}`},
		{"ConsumeHandoffResponse", `{"ok":true,"payload":{"bytesBase64":"iVBORw==","mimeType":"image/png","filename":"shot.png","createdAt":1700000000000,"byteLength":4,"resized":true,"originalWidth":4000,"originalHeight":3000}}`},
		{"AckHandoffRequest", `{"type":"photodew:ack-handoff","handoffId":"handoff_12345678"}`},
		{"AckHandoffResponse", `{"ok":true}`},
	}
	for _, g := range goldenExt {
		if err := validateAgainstDef(extSchema, g.def, decodeJSONValue(t, []byte(g.raw))); err != nil {
			t.Fatalf("extension golden %s failed validation: %v", g.def, err)
		}
	}

	// README must exist and carry MIT license notice
	readmeBytes, err := os.ReadFile(filepath.Join("..", "..", "spec", "contract-v1", "README.md"))
	if err != nil {
		t.Fatalf("read spec/contract-v1/README.md: %v", err)
	}
	readme := string(readmeBytes)
	for _, needle := range []string{"MIT", "Strict Capability Gating", "agent.hello"} {
		if !strings.Contains(readme, needle) {
			t.Fatalf("spec/contract-v1/README.md missing required section/term %q", needle)
		}
	}
}

func TestGoldenServerResponsesMatchAgentContractV1(t *testing.T) {
	schema := loadContractSchema(t, "agent-rpc-v1.schema.json")

	token := "0123456789abcdef0123456789abcdef"
	wsDir := t.TempDir()
	assetDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(assetDir, "sample.cube"), []byte("LUT_3D_SIZE 17\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "existing.png"), []byte("png-raw"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", token, reg, nil)
	srv.Workspace = workspace.NewManager(filepath.Join(t.TempDir(), "ws.json"))
	srv.Assets = assets.NewRegistry(filepath.Join(t.TempDir(), "assets.json"))
	root, err := srv.Workspace.AddRoot(wsDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Assets.AddDir(assetDir); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	callRPC := func(id, method string, params any, withToken bool) *httptest.ResponseRecorder {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", bytes.NewReader(payload))
		req.Header.Set("Origin", "https://photodew.com")
		req.Header.Set("Content-Type", "application/json")
		if withToken {
			req.Header.Set("X-PhotoDew-Token", token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	validateRPCSuccess := func(name string, rec *httptest.ResponseRecorder, resultDef string) map[string]any {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d (%s)", name, rec.Code, rec.Body.String())
		}
		v := decodeJSONValue(t, rec.Body.Bytes())
		if err := validateAgainstDef(schema, "RpcReply", v); err != nil {
			t.Fatalf("%s: RpcReply schema violation: %v", name, err)
		}
		m := v.(map[string]any)
		if err := validateAgainstDef(schema, resultDef, m["result"]); err != nil {
			t.Fatalf("%s: result %s schema violation: %v (body=%s)", name, resultDef, err, rec.Body.String())
		}
		return m["result"].(map[string]any)
	}

	// 1. agent.hello (unpaired & paired)
	helloRes := validateRPCSuccess("agent.hello(unpaired)", callRPC("1", "agent.hello", map[string]any{}, false), "HelloResult")
	if helloRes["paired"] != false {
		t.Fatalf("expected paired=false, got %v", helloRes["paired"])
	}
	helloPaired := validateRPCSuccess("agent.hello(paired)", callRPC("2", "agent.hello", map[string]any{}, true), "HelloResult")
	if helloPaired["paired"] != true {
		t.Fatalf("expected paired=true, got %v", helloPaired["paired"])
	}

	// 2. agent.pair & agent.ping
	validateRPCSuccess("agent.pair", callRPC("3", "agent.pair", map[string]any{"code": token}, false), "PairResult")
	validateRPCSuccess("agent.ping", callRPC("4", "agent.ping", map[string]any{}, false), "PingResult")

	// 3. agent.fonts.list, agent.icc.list, agent.models.list (unauthenticated read-only)
	validateRPCSuccess("agent.fonts.list", callRPC("5", "agent.fonts.list", map[string]any{}, false), "FontsListResult")
	validateRPCSuccess("agent.icc.list", callRPC("6", "agent.icc.list", map[string]any{}, false), "ICCListResult")
	validateRPCSuccess("agent.models.list", callRPC("7", "agent.models.list", map[string]any{}, false), "ModelsListResult")

	// 4. agent.assets.list (unauthenticated -> 401 RpcReply; authenticated -> AssetsListResult)
	unauthAssets := callRPC("8", "agent.assets.list", map[string]any{"kind": "all"}, false)
	if unauthAssets.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated agent.assets.list, got %d", unauthAssets.Code)
	}
	if err := validateAgainstDef(schema, "RpcReply", decodeJSONValue(t, unauthAssets.Body.Bytes())); err != nil {
		t.Fatalf("unauthenticated agent.assets.list reply failed RpcReply schema: %v", err)
	}
	validateRPCSuccess("agent.assets.list(auth)", callRPC("9", "agent.assets.list", map[string]any{"kind": "all"}, true), "AssetsListResult")

	// 5. Workspace lifecycle: roots -> PUT /workspace/file -> agent.workspace.list (with versionCount!) -> versions -> restore
	validateRPCSuccess("agent.workspace.roots", callRPC("10", "agent.workspace.roots", map[string]any{}, true), "WorkspaceRootsResult")

	putReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:43123/workspace/file?rootId="+root.RootID+"&relPath=poster.psd&kind=manual&label=v1", strings.NewReader("psd-v1"))
	putReq.Header.Set("Origin", "https://photodew.com")
	putReq.Header.Set("X-PhotoDew-Token", token)
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /workspace/file failed: %d %s", putRec.Code, putRec.Body.String())
	}
	if err := validateAgainstDef(schema, "WorkspaceWriteResult", decodeJSONValue(t, putRec.Body.Bytes())); err != nil {
		t.Fatalf("PUT /workspace/file failed WorkspaceWriteResult schema: %v", err)
	}

	wsListRes := validateRPCSuccess("agent.workspace.list", callRPC("11", "agent.workspace.list", map[string]any{"rootId": root.RootID}, true), "WorkspaceListResult")
	if len(wsListRes["files"].([]any)) != 2 {
		t.Fatalf("expected 2 workspace files, got %v", wsListRes["files"])
	}
	versRes := validateRPCSuccess("agent.workspace.versions", callRPC("12", "agent.workspace.versions", map[string]any{"rootId": root.RootID, "relPath": "poster.psd"}, true), "WorkspaceVersionsResult")
	verID := versRes["versions"].([]any)[0].(map[string]any)["versionId"].(string)
	validateRPCSuccess("agent.workspace.restore", callRPC("13", "agent.workspace.restore", map[string]any{"rootId": root.RootID, "relPath": "poster.psd", "versionId": verID}, true), "WorkspaceWriteResult")

	// 6. POST /artifacts success + structured error
	rgba := make([]byte, 2*2*4)
	artReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/artifacts", bytes.NewReader(rgba))
	artReq.Header.Set("Origin", "https://photodew.com")
	artReq.Header.Set("X-PhotoDew-Token", token)
	artReq.Header.Set("X-PhotoDew-Width", "2")
	artReq.Header.Set("X-PhotoDew-Height", "2")
	artRec := httptest.NewRecorder()
	h.ServeHTTP(artRec, artReq)
	if artRec.Code != http.StatusOK {
		t.Fatalf("POST /artifacts failed: %d %s", artRec.Code, artRec.Body.String())
	}
	if err := validateAgainstDef(schema, "ArtifactUploadResponse", decodeJSONValue(t, artRec.Body.Bytes())); err != nil {
		t.Fatalf("POST /artifacts failed ArtifactUploadResponse schema: %v", err)
	}

	// 7. Structured HTTP error envelopes validated against HttpErrorEnvelope schema
	errReqs := []*http.Request{
		func() *http.Request {
			r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/workspace/file?rootId=missing&relPath=a.psd", nil)
			r.Header.Set("Origin", "https://photodew.com")
			r.Header.Set("X-PhotoDew-Token", token)
			return r
		}(),
		func() *http.Request {
			r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/assets/missing", nil)
			r.Header.Set("Origin", "https://photodew.com")
			return r
		}(),
		func() *http.Request {
			r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/fonts/missing", nil)
			r.Header.Set("Origin", "https://photodew.com")
			return r
		}(),
		func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/api/open-url", strings.NewReader(`{"url":"http://insecure.example"}`))
			return r
		}(),
	}
	for i, er := range errReqs {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, er)
		if rec.Code < 400 {
			t.Fatalf("errReq[%d] expected 4xx/5xx, got %d", i, rec.Code)
		}
		if err := validateAgainstDef(schema, "HttpErrorEnvelope", decodeJSONValue(t, rec.Body.Bytes())); err != nil {
			t.Fatalf("errReq[%d] (%s) failed HttpErrorEnvelope schema: %v (body=%s)", i, er.URL.Path, err, rec.Body.String())
		}
	}

	// 8. Binary route security headers match x-headers.response.binarySecurityHeaders
	assetRef := srv.Assets.List("all")[0].AssetRef
	binReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/assets/"+assetRef, nil)
	binReq.Header.Set("Origin", "https://photodew.com")
	binReq.Header.Set("X-PhotoDew-Token", token)
	binRec := httptest.NewRecorder()
	h.ServeHTTP(binRec, binReq)
	if binRec.Code != http.StatusOK {
		t.Fatalf("GET /assets/%s failed: %d", assetRef, binRec.Code)
	}
	secHdrs := schema["x-headers"].(map[string]any)["response"].(map[string]any)["binarySecurityHeaders"].(map[string]any)
	for k, want := range secHdrs {
		if got := binRec.Header().Get(k); got != want.(string) {
			t.Fatalf("binary route header %s=%q, want %q", k, got, want)
		}
	}

	// 9. SSE /events golden frames ("ready" + "job") validated against schema
	sseCtx, sseCancel := context.WithCancel(context.Background())
	sseReady := make(chan struct{})
	sseDone := make(chan string, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/events", nil).WithContext(sseCtx)
		req.Header.Set("Origin", "https://photodew.com")
		req.Header.Set("X-PhotoDew-Token", token)
		rec := &notifyFlushRecorder{
			ResponseRecorder: httptest.NewRecorder(),
			onFlush: func() {
				select {
				case <-sseReady:
				default:
					close(sseReady)
				}
			},
		}
		h.ServeHTTP(rec, req)
		sseDone <- rec.Body.String()
	}()
	select {
	case <-sseReady:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE stream did not flush ready event")
	}
	srv.broadcastJobEvent(models.Job{
		ID:       "dl_u2netp_golden",
		Kind:     "model.download",
		State:    "running",
		Progress: 0.5,
		ModelID:  "u2netp",
	})
	time.Sleep(30 * time.Millisecond)
	sseCancel()
	sseBody := <-sseDone

	var sawReady, sawJob bool
	for _, block := range strings.Split(sseBody, "\n\n") {
		var evName, evData string
		for _, line := range strings.Split(strings.TrimSpace(block), "\n") {
			if strings.HasPrefix(line, "event: ") {
				evName = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				evData = strings.TrimPrefix(line, "data: ")
			}
		}
		switch evName {
		case "ready":
			sawReady = true
			if err := validateAgainstDef(schema, "SseReadyEventData", decodeJSONValue(t, []byte(evData))); err != nil {
				t.Fatalf("SSE ready payload failed schema: %v (data=%s)", err, evData)
			}
		case "job":
			sawJob = true
			if err := validateAgainstDef(schema, "Job", decodeJSONValue(t, []byte(evData))); err != nil {
				t.Fatalf("SSE job payload failed schema: %v (data=%s)", err, evData)
			}
		}
	}
	if !sawReady || !sawJob {
		t.Fatalf("expected both SSE ready and job events, got sawReady=%v sawJob=%v body=%q", sawReady, sawJob, sseBody)
	}

	// 10. agent.model.cancel & agent.unpair
	validateRPCSuccess("agent.model.cancel", callRPC("14", "agent.model.cancel", map[string]any{"jobId": "nonexistent"}, true), "ModelCancelResult")
	validateRPCSuccess("agent.unpair", callRPC("15", "agent.unpair", map[string]any{}, true), "UnpairResult")
}
