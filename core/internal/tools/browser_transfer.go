package tools

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
	"github.com/Ady-JK/paladin/core/internal/jsonx"
)

const maxBrowserTransfer = 8 << 20

// BrowserUploadArgs is the model-facing upload shape shared with the permission gate.
type BrowserUploadArgs struct {
	Action string   `json:"action"`
	Paths  []string `json:"file_paths"`
}

type BrowserUpload struct {
	Name     string `json:"name"`
	MIMEType string `json:"mimeType"`
	Data     []byte `json:"data"`
}

func browserUploads(paths []string, ctx *ToolCtx) ([]BrowserUpload, error) {
	if len(paths) == 0 || len(paths) > 8 {
		return nil, ArgsError("browser: upload requires one to eight file_paths")
	}
	var files []BrowserUpload
	total := 0
	for _, path := range paths {
		resolved, _, err := ResolveScopedPath("read", "path", path, ctx.Workspace)
		if err != nil {
			return nil, err
		}
		// Inspect before opening: opening a pipe can block before f.Stat.
		info, err := os.Stat(resolved)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > maxBrowserTransfer {
			return nil, ArgsError("browser: upload requires regular files totaling at most 8 MiB")
		}
		f, err := os.Open(resolved)
		if err != nil {
			return nil, err
		}
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxBrowserTransfer {
			_ = f.Close()
			return nil, ArgsError("browser: upload requires regular files totaling at most 8 MiB")
		}
		data, readErr := io.ReadAll(io.LimitReader(f, int64(maxBrowserTransfer-total)+1))
		closeErr := f.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		total += len(data)
		if total > maxBrowserTransfer {
			return nil, ArgsError("browser: upload exceeds 8 MiB")
		}
		files = append(files, BrowserUpload{Name: filepath.Base(resolved), MIMEType: http.DetectContentType(data), Data: data})
	}
	return files, nil
}

func browserDownload(reply BrowserReply, ctx *ToolCtx) (RichOutput, error) {
	if ctx.SessionDir == "" || reply.FileName == "" {
		return RichOutput{}, ArgsError("browser: downloaded file metadata is missing")
	}
	if len(reply.FileBase64) > base64.StdEncoding.EncodedLen(maxBrowserTransfer) {
		return RichOutput{}, ArgsError("browser: download exceeds 8 MiB")
	}
	data, err := base64.StdEncoding.DecodeString(reply.FileBase64)
	if err != nil || len(data) > maxBrowserTransfer {
		return RichOutput{}, ArgsError("browser: invalid download bytes")
	}
	dir := filepath.Join(ctx.SessionDir, "browser", "downloads")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return RichOutput{}, err
	}
	ext := filepath.Ext(reply.FileName)
	if len(ext) > 20 || strings.ContainsAny(ext, `/\:*?"<>|`+"\r\n\x00") {
		ext = ""
	}
	file, err := os.CreateTemp(dir, "download-*"+ext)
	if err != nil {
		return RichOutput{}, err
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return RichOutput{}, err
	}
	if err := atomicfile.Write(path, data); err != nil {
		_ = os.Remove(path)
		return RichOutput{}, err
	}
	var metadata any
	if len(reply.Result) > 0 {
		_ = json.Unmarshal(reply.Result, &metadata)
	}
	return RichOutput{Content: string(jsonx.MustMarshal(map[string]any{"path": path, "name": filepath.Base(reply.FileName), "size": len(data), "result": metadata, "note": fmt.Sprintf("Downloaded file saved in this session (%d bytes).", len(data))}))}, nil
}
