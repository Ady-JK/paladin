// IDE RPC decoding and delegation. The central registry stays in methods.go.

package main

import (
	"encoding/json"

	"github.com/Ady-JK/paladin/core/internal/runtime"
	"github.com/Ady-JK/paladin/core/internal/tools"
)

func rpcIDEList(rt *runtime.AgentRuntime, a args) (any, error) {
	return rt.IDEList(a.str("cwd"), a.str("path"), runtime.IDEExplorerSettings{HideIgnored: a.flag("hideIgnored"), HideDotFolders: a.flag("hideDotFolders")})
}

func rpcIDESearch(_ *runtime.AgentRuntime, a args) (any, error) {
	return tools.IDESearch(a.str("cwd"), a.str("query"))
}

func rpcIDEDiagnose(rt *runtime.AgentRuntime, a args) (any, error) {
	var params struct {
		Cwd     string  `json:"cwd"`
		Path    string  `json:"path"`
		Content *string `json:"content"`
	}
	if err := a.decode(&params); err != nil {
		return nil, err
	}
	if params.Content == nil {
		return nil, tools.ArgsError("editor diagnostics require content")
	}
	return rt.IDEDiagnose(params.Cwd, params.Path, *params.Content)
}

func rpcIDELayoutGet(rt *runtime.AgentRuntime, a args) (any, error) {
	return rt.IDELayoutGet(a.str("cwd"))
}

func rpcIDELayoutSet(rt *runtime.AgentRuntime, a args) (any, error) {
	var params struct {
		Cwd    string          `json:"cwd"`
		Layout json.RawMessage `json:"layout"`
	}
	if err := a.decode(&params); err != nil {
		return nil, err
	}
	return true, rt.IDELayoutSet(params.Cwd, params.Layout)
}

func rpcIDEExplorerSettingsGet(_ *runtime.AgentRuntime, a args) (any, error) {
	return runtime.IDEExplorerSettingsGet(a.str("cwd"))
}

func rpcIDEExplorerSettingsSet(_ *runtime.AgentRuntime, a args) (any, error) {
	return true, runtime.IDEExplorerSettingsSet(a.str("cwd"), runtime.IDEExplorerSettings{HideIgnored: a.flag("hideIgnored"), HideDotFolders: a.flag("hideDotFolders")})
}

func rpcIDEReadFile(_ *runtime.AgentRuntime, a args) (any, error) {
	return runtime.IDEReadFile(a.str("cwd"), a.str("path"))
}

func rpcIDEFileStatuses(rt *runtime.AgentRuntime, a args) (any, error) {
	var params struct {
		Cwd   string                 `json:"cwd"`
		Files []runtime.IDEFileCheck `json:"files"`
	}
	if err := a.decode(&params); err != nil {
		return nil, err
	}
	return rt.IDEFileStatuses(params.Cwd, params.Files)
}

func rpcIDESaveFile(rt *runtime.AgentRuntime, a args) (any, error) {
	var params struct {
		Cwd     string  `json:"cwd"`
		Path    string  `json:"path"`
		Content *string `json:"content"`
		Version string  `json:"version"`
	}
	if err := a.decode(&params); err != nil {
		return nil, err
	}
	if params.Content == nil {
		return nil, tools.ArgsError("IDE save requires text content")
	}
	return rt.IDESaveFile(params.Cwd, params.Path, *params.Content, params.Version)
}
