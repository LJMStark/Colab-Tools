package main

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/uiapp"
)

const expectedBundleIdentifier = "io.github.ljmstark.colabtools"

func TestVersionAndIdentitySync(t *testing.T) {
	raw, err := os.ReadFile("mygo.json")
	if err != nil {
		t.Fatalf("read mygo.json: %v", err)
	}
	var cfg struct {
		Identifier string `json:"identifier"`
		Version    string `json:"version"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse mygo.json: %v", err)
	}
	if cfg.Identifier != expectedBundleIdentifier {
		t.Fatalf("mygo.json identifier = %q, want %q (installed updaters rely on stable identifier)", cfg.Identifier, expectedBundleIdentifier)
	}
	if cfg.Version != app.AppVersion {
		t.Fatalf("version mismatch: mygo.json has %q, internal/app.AppVersion has %q", cfg.Version, app.AppVersion)
	}

	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	if !strings.Contains(string(changelog), "## ["+cfg.Version+"]") {
		t.Fatalf("CHANGELOG.md missing heading for version %q", cfg.Version)
	}

	downloadBase := "https://github.com/LJMStark/Colab-Tools/releases/download/v" + cfg.Version + "/"
	requiredAssets := []string{
		"Colab-Tools-v" + cfg.Version + "-macOS-arm64.zip",
		"Colab-Tools-v" + cfg.Version + "-macOS-x86_64.zip",
		"Colab-Tools-v" + cfg.Version + "-Windows-x86_64.zip",
	}
	for _, readme := range []string{"README.md", "README.zh-CN.md"} {
		body, err := os.ReadFile(readme)
		if err != nil {
			t.Fatalf("read %s: %v", readme, err)
		}
		// A filename in an HTML comment cannot update a user's download.
		text := regexp.MustCompile(`(?s)<!--.*?-->`).ReplaceAllString(string(body), "")
		if !strings.Contains(text, "| v"+cfg.Version+" ") {
			t.Errorf("%s download table must show v%s", readme, cfg.Version)
		}
		for _, asset := range requiredAssets {
			url := downloadBase + asset
			if !strings.Contains(text, "]("+url+")") {
				t.Errorf("%s missing download link to %s", readme, url)
			}
		}
	}
}

func TestPackageLayeringAndZeroCGO(t *testing.T) {
	const moduleInternalPrefix = "github.com/LJMStark/Colab-Tools/internal/"
	fset := token.NewFileSet()

	walkGoFiles(t, ".", true, func(rel string) {
		file, err := parser.ParseFile(fset, rel, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		isCoreNonTest := strings.HasPrefix(rel, "internal/core/") && !strings.HasSuffix(rel, "_test.go")
		for _, imp := range file.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if p == "C" {
				t.Errorf("%s imports \"C\"; repo requires zero CGO", rel)
			}
			if isCoreNonTest && strings.HasPrefix(p, moduleInternalPrefix) && p != moduleInternalPrefix+"core" {
				t.Errorf("%s imports %q; internal/core must not depend on other internal packages", rel, p)
			}
		}
	})
}

func TestNoDirectCloudExecCommand(t *testing.T) {
	// Native OS helpers legitimately run host-local binaries outside internal/runner.
	allowedFiles := map[string]bool{
		"internal/app/platform_unix.go":     true,
		"internal/app/platform_windows.go":  true,
		"internal/app/service.go":           true, // osascript notification
		"internal/updater/helper_darwin.go": true,
		"internal/updater/updater.go":       true,
	}
	fset := token.NewFileSet()

	walkGoFiles(t, ".", false, func(rel string) {
		if strings.HasPrefix(rel, "internal/runner/") {
			return
		}
		file, err := parser.ParseFile(fset, rel, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkgIdent, ok := sel.X.(*ast.Ident)
			if !ok || pkgIdent.Name != "exec" || (sel.Sel.Name != "Command" && sel.Sel.Name != "CommandContext") {
				return true
			}
			pos := fset.Position(call.Pos())
			if !allowedFiles[rel] {
				t.Errorf("%s:%d calls exec.%s outside internal/runner; route cloud/CLI subprocesses through internal/runner so Windows stays inside Ubuntu-24.04 WSL", rel, pos.Line, sel.Sel.Name)
				return true
			}
			argIdx := 0
			if sel.Sel.Name == "CommandContext" {
				argIdx = 1
			}
			if argIdx < len(call.Args) {
				if lit, ok := call.Args[argIdx].(*ast.BasicLit); ok {
					cmdName := strings.Trim(lit.Value, "`\"")
					if cmdName == "colab" {
						t.Errorf("%s:%d invokes %q directly via exec.%s; must use internal/runner", rel, pos.Line, cmdName, sel.Sel.Name)
					}
					if rel == "internal/app/service.go" && cmdName != "osascript" {
						t.Errorf("%s:%d calls exec.%s(%q); only osascript is whitelisted in service.go", rel, pos.Line, sel.Sel.Name, cmdName)
					}
				}
			}
			return true
		})
	})
}

func TestUIAppSnapshotAndImmediateModeBoundaries(t *testing.T) {
	// 1. Immediate-mode UI structs must never store ui.Element or ui.Context across frames.
	for _, typ := range []reflect.Type{reflect.TypeFor[uiapp.MainUI](), reflect.TypeFor[uiapp.PopoverUI]()} {
		for i := range typ.NumField() {
			f := typ.Field(i)
			ts := f.Type.String()
			if strings.Contains(ts, "ui.Element") || strings.Contains(ts, "ui.Context") {
				t.Errorf("%s.%s has forbidden immediate-mode field type %s", typ.Name(), f.Name, ts)
			}
		}
	}

	// 2. Non-test UI files must read Service via snapshot methods, never .Settings or .Runtime directly.
	// 3. User-facing UI literals must not leak raw internal jargon or unambiguous GLOSSARY.md avoid terms.
	//    (Note: "节点" is excluded here because it legitimately names ComfyUI custom nodes.)
	forbiddenTerms := []string{
		"FUSE", "STDOUT", "[?]",
		"显存版本", "跨模型降级", "全局配置", "保底配置", "跨模型保底开关", "冷重启", "停机更新", "容器", "服务器",
	}
	fset := token.NewFileSet()
	walkGoFiles(t, "internal/uiapp", false, func(rel string) {
		file, err := parser.ParseFile(fset, rel, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if x.Sel.Name == "Settings" || x.Sel.Name == "Runtime" {
					pos := fset.Position(x.Pos())
					t.Errorf("%s:%d accesses .%s directly; use Service snapshot methods instead", rel, pos.Line, x.Sel.Name)
				}
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				val := strings.Trim(x.Value, "`\"")
				for _, term := range forbiddenTerms {
					if strings.Contains(val, term) {
						pos := fset.Position(x.Pos())
						t.Errorf("%s:%d string literal contains forbidden jargon/avoid term %q; use GLOSSARY.md vocabulary or move details to RawDetail", rel, pos.Line, term)
					}
				}
			}
			return true
		})
	})
}

func TestShellScriptsParitySyntaxLFAndContracts(t *testing.T) {
	llmTemplate, err := os.ReadFile("scripts/templates/llm-proxy.sh")
	if err != nil {
		t.Fatalf("read llm-proxy.sh: %v", err)
	}
	llmRemote, err := os.ReadFile("scripts/remote/start_server.sh")
	if err != nil {
		t.Fatalf("read start_server.sh: %v", err)
	}
	if !bytes.Equal(llmTemplate, llmRemote) {
		t.Fatalf("scripts/templates/llm-proxy.sh and scripts/remote/start_server.sh differ; keep them byte-identical")
	}

	globs := []string{
		"scripts/package.sh",
		"scripts/remote/start_server.sh",
		"scripts/templates/*.sh",
		"resources/darwin-amd64/*.sh",
		"docs/examples/*.sh",
	}
	var scripts []string
	for _, g := range globs {
		matches, err := filepath.Glob(g)
		if err != nil {
			t.Fatalf("glob %s: %v", g, err)
		}
		if len(matches) == 0 {
			t.Fatalf("glob %s matched no scripts", g)
		}
		scripts = append(scripts, matches...)
	}

	bashPath, hasBash := exec.LookPath("bash")
	for _, path := range scripts {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if bytes.Contains(data, []byte("\r\n")) {
			t.Errorf("%s contains CRLF line endings; *.sh must stay LF for Linux execution", path)
		}
		if hasBash == nil {
			cmd := exec.Command(bashPath, "-n", path)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("bash -n %s failed: %v\n%s", path, err, out)
			}
		}
	}

	// Verify security & protocol contracts in built-in embedded templates.
	comfyBytes, err := os.ReadFile("scripts/templates/comfyui-deploy.sh")
	if err != nil {
		t.Fatalf("read comfyui-deploy.sh: %v", err)
	}
	comfy := string(comfyBytes)
	for _, want := range []string{
		"--listen 127.0.0.1",
		"FLUSH_OK",
		`write_status "画布已就绪" "待命" "0 排队" "1.0" "unset"`,
	} {
		if !strings.Contains(comfy, want) {
			t.Errorf("comfyui-deploy.sh missing required contract snippet %q", want)
		}
	}
	for i, line := range strings.Split(comfy, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "pkill ") {
			continue
		}
		if strings.Contains(trimmed, "cloudflared") && strings.Contains(trimmed, "tunnel") {
			t.Errorf("comfyui-deploy.sh:%d appears to launch a cloudflared tunnel; video mode must use encrypted 127.0.0.1 SSH tunnel only", i+1)
		}
	}

	llm := string(llmTemplate)
	for _, want := range []string{
		"--host 127.0.0.1",
		`--api-key-file "$LOCAL_KEY_FILE"`,
		`write_status "大模型已就绪" "在线" "${ALIAS}" "1.0" "unset"`,
	} {
		if !strings.Contains(llm, want) {
			t.Errorf("llm-proxy.sh missing required contract snippet %q", want)
		}
	}
	// Every detached setsid/background launch holding flock fd 9 must close fd 9 via 9>&-.
	bgRe := regexp.MustCompile(`(?m)^[^#\n]*&\s*$`)
	for _, loc := range bgRe.FindAllStringIndex(llm, -1) {
		line := strings.TrimSpace(llm[loc[0]:loc[1]])
		if !strings.Contains(line, "9>&-") {
			t.Errorf("llm-proxy.sh background command missing 9>&- to release flock fd 9: %q", line)
		}
	}

	// Compile embedded Python heredocs (PY / PYTHON / EOF_PY) when python3 is available.
	if pyPath, err := exec.LookPath("python3"); err == nil {
		for _, path := range []string{"scripts/templates/comfyui-deploy.sh", "scripts/templates/llm-proxy.sh"} {
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			blocks := findHeredocBlocks(string(src))
			if len(blocks) == 0 {
				t.Fatalf("no Python heredoc found in %s", path)
			}
			tmpDir := t.TempDir()
			for idx, code := range blocks {
				pyFile := filepath.Join(tmpDir, filepath.Base(path)+"_"+string(rune('a'+idx))+".py")
				if err := os.WriteFile(pyFile, []byte(code), 0o600); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(pyPath, "-m", "py_compile", pyFile)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Errorf("%s python heredoc #%d failed py_compile: %v\n%s", path, idx+1, err, out)
				}
			}
		}
	}
}

func findHeredocBlocks(src string) []string {
	openRe := regexp.MustCompile(`<<'?(PY|PYTHON|EOF_PY)'?(?:\s|$)`)
	lines := strings.Split(src, "\n")
	var blocks []string
	for i := 0; i < len(lines); i++ {
		m := openRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		tag := m[1]
		var buf []string
		for j := i + 1; j < len(lines); j++ {
			if lines[j] == tag {
				blocks = append(blocks, strings.Join(buf, "\n")+"\n")
				i = j
				break
			}
			buf = append(buf, lines[j])
		}
	}
	return blocks
}

func TestRepoHygieneAndWorkflowGuards(t *testing.T) {
	relWorkflow, err := os.ReadFile(".github/workflows/release.yml")
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	relText := string(relWorkflow)
	if !strings.Contains(relText, "workflow_dispatch:") {
		t.Errorf("release.yml must stay manually triggered via workflow_dispatch")
	}
	if regexp.MustCompile(`(?m)^\s*(push|tags):`).MatchString(relText) {
		t.Errorf("release.yml must not auto-trigger on push/tags (avoids racing local gh release create)")
	}

	ciWorkflow, err := os.ReadFile(".github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	ciText := string(ciWorkflow)
	for _, want := range []string{
		"go tool mygo vet .",
		"GOOS=windows GOARCH=amd64 go vet ./...",
		"cmp -s scripts/templates/llm-proxy.sh scripts/remote/start_server.sh",
	} {
		if !strings.Contains(ciText, want) {
			t.Errorf("ci.yml missing required gate %q", want)
		}
	}

	gitPath, err := exec.LookPath("git")
	if err != nil {
		return
	}
	out, err := exec.Command(gitPath, "ls-files").Output()
	if err != nil {
		return
	}

	localPathRe := regexp.MustCompile(`/Users/[A-Za-z0-9._-]+/`)
	privatePrefixes := []string{"AGENTS.md", "CLAUDE.md", "GLOSSARY.md", "docs/adr/", "docs/agents/"}
	enforcePrivateExclusion := os.Getenv("CI") != ""
	if excl, err := os.ReadFile(".git/info/exclude"); err == nil && strings.Contains(string(excl), "AGENTS.md") {
		enforcePrivateExclusion = true
	}

	for _, rel := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if rel == "" {
			continue
		}
		if enforcePrivateExclusion {
			for _, p := range privatePrefixes {
				if rel == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(rel, p)) {
					t.Errorf("%s is a local-only agent doc and must not be tracked in git", rel)
				}
			}
		}
		ext := strings.ToLower(filepath.Ext(rel))
		switch ext {
		case ".png", ".icns", ".ico", ".jpg", ".jpeg", ".gif", ".zip", ".pdf":
			continue
		}
		if rel == "repo_invariants_test.go" {
			continue
		}
		data, err := os.ReadFile(rel)
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			continue
		}
		for _, m := range localPathRe.FindAllString(string(data), -1) {
			// Skip generic documentation placeholders like /Users/<user>/ or /Users/example/.
			if m == "/Users/example/" || m == "/Users/you/" || m == "/Users/alice/" || m == "/Users/user/" {
				continue
			}
			t.Errorf("%s contains local macOS user path %q", rel, m)
			break
		}
	}
}

func walkGoFiles(t *testing.T, root string, includeTests bool, fn func(rel string)) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "build" || name == "vendor" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		if !includeTests && strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fn(filepath.ToSlash(filepath.Clean(path)))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}
