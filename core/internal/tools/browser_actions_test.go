package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBrowserInteractionArgumentsReachDesktop(t *testing.T) {
	browser := NewBrowserTool()
	var request BrowserRequest
	browser.SetSink(func(req BrowserRequest) {
		request = req
		browser.Reply(BrowserReply{ID: req.ID, OK: true})
	})
	ctx := &ToolCtx{SessionID: "s", Cancel: context.Background()}
	vertical := 600.0
	for _, test := range []struct {
		raw  string
		want BrowserRequest
	}{
		{`{"action":"check","role":"checkbox","name":"Accept","frame_path":["#frame"],"tab_id":"tab-2"}`, BrowserRequest{Action: "check", Role: "checkbox", Name: "Accept", FramePath: []string{"#frame"}, TabID: "tab-2"}},
		{`{"action":"scroll","delta_x":25,"delta_y":600}`, BrowserRequest{Action: "scroll", DeltaX: 25, DeltaY: &vertical}},
		{`{"action":"drag","selector":"#source","target_selector":"#target"}`, BrowserRequest{Action: "drag", Selector: "#source", TargetSelector: "#target"}},
		{`{"action":"frames"}`, BrowserRequest{Action: "frames"}},
		{`{"action":"diagnostics"}`, BrowserRequest{Action: "diagnostics"}},
		{`{"action":"dialog","accept":true,"text":"Ada"}`, BrowserRequest{Action: "dialog", Accept: true, Text: "Ada"}},
		{`{"action":"viewport","width":390,"height":844,"mobile":true}`, BrowserRequest{Action: "viewport", Width: 390, Height: 844, Mobile: true}},
		{`{"action":"wait","selector":"#spinner","wait_state":"hidden"}`, BrowserRequest{Action: "wait", Selector: "#spinner", WaitState: "hidden"}},
	} {
		if _, err := browser.CallRich(json.RawMessage(test.raw), ctx); err != nil {
			t.Fatalf("%s: %v", test.raw, err)
		}
		request.ID, request.Event, request.SessionID = "", "", ""
		if !reflect.DeepEqual(request, test.want) {
			t.Fatalf("%s: got %+v, want %+v", test.raw, request, test.want)
		}
	}
}

func TestBrowserHorizontalScrollPreservesExplicitZero(t *testing.T) {
	browser := NewBrowserTool()
	browser.SetSink(func(req BrowserRequest) {
		wire, _ := json.Marshal(req)
		var fields map[string]any
		_ = json.Unmarshal(wire, &fields)
		if y, ok := fields["deltaY"]; !ok || y != float64(0) {
			t.Errorf("explicit zero vertical delta was lost: %s", wire)
		}
		browser.Reply(BrowserReply{ID: req.ID, OK: true})
	})
	if _, err := browser.CallRich(json.RawMessage(`{"action":"scroll","delta_x":200,"delta_y":0}`), &ToolCtx{SessionID: "s"}); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserUploadAndDownloadBytesStayInSession(t *testing.T) {
	browser := NewBrowserTool()
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture.txt")
	if err := os.WriteFile(path, []byte("upload fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	browser.SetSink(func(req BrowserRequest) {
		reply := BrowserReply{ID: req.ID, OK: true}
		if req.Action == "upload" {
			if len(req.Files) != 1 || string(req.Files[0].Data) != "upload fixture" || req.Files[0].Name != "fixture.txt" {
				t.Errorf("upload metadata or bytes missing")
			}
		} else {
			reply.FileName = "../result.txt"
			reply.FileBase64 = base64.StdEncoding.EncodeToString([]byte("download fixture"))
		}
		browser.Reply(reply)
	})
	ctx := &ToolCtx{SessionID: "s", Workspace: dir, SessionDir: t.TempDir(), Cancel: context.Background()}
	args, _ := json.Marshal(map[string]any{"action": "upload", "selector": "input[type=file]", "file_paths": []string{path}})
	if _, err := browser.CallRich(args, ctx); err != nil {
		t.Fatal(err)
	}
	out, err := browser.CallRich(json.RawMessage(`{"action":"download","download_id":"file-1"}`), ctx)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(out.Content), &result); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(filepath.Join(ctx.SessionDir, "browser", "downloads"), result.Path)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		t.Fatal("download escaped the session")
	}
	data, err := os.ReadFile(result.Path)
	if err != nil || string(data) != "download fixture" {
		t.Fatalf("saved download: %v", err)
	}
}

func TestBrowserTransferLimitsAndMissingFiles(t *testing.T) {
	ctx := &ToolCtx{SessionID: "s", Workspace: t.TempDir(), SessionDir: t.TempDir(), Cancel: context.Background()}
	if _, err := browserUploads([]string{filepath.Join(ctx.Workspace, "missing")}, ctx); err == nil {
		t.Fatal("accepted missing upload")
	}
	if _, err := browserUploads(nil, ctx); err == nil {
		t.Fatal("accepted empty upload list")
	}
	if _, err := browserUploads([]string{ctx.Workspace}, ctx); err == nil {
		t.Fatal("accepted directory upload")
	}
	if _, err := browserUploads([]string{"relative.txt"}, ctx); err == nil {
		t.Fatal("accepted relative upload path")
	}
	large, err := os.CreateTemp(ctx.Workspace, "large-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := large.Truncate(maxBrowserTransfer + 1); err != nil {
		t.Fatal(err)
	}
	if err := large.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := browserUploads([]string{large.Name()}, ctx); err == nil {
		t.Fatal("accepted oversized upload")
	}
	if _, err := browserDownload(BrowserReply{FileName: "x", FileBase64: strings.Repeat("A", base64.StdEncoding.EncodedLen(maxBrowserTransfer)+4)}, ctx); err == nil {
		t.Fatal("accepted oversized download")
	}
	if _, err := browserDownload(BrowserReply{FileName: "x", FileBase64: "invalid"}, ctx); err == nil {
		t.Fatal("accepted invalid download")
	}
}
