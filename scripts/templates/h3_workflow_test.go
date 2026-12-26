package templates

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func installH3Workflow(t *testing.T, variant string) string {
	t.Helper()
	for _, tool := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	root := t.TempDir()
	const graph = `{"version":0.4,"nodes":[{"id":1,"type":"HyperFlowLoader","widgets_values":["minimax_h3_fl2va-old.safetensors"]},{"id":2,"type":"MiniMaxH3ImageToVideo"},{"id":3,"type":"LoadImage","widgets_values":["first_frame.png"]},{"id":4,"type":"SaveVideo"}],"links":[[1,1,0,2,0,"MODEL"]]}`
	model := "minimax_h3_fl2va_hyperflow_flash_int8_convrot.safetensors"
	if variant == "flash_gguf" {
		model = "minimax_h3_fl2va_hyperflow_flash_14b-Q6_K.gguf"
	}
	for name, content := range map[string]string{
		"models/diffusion_models/" + model:                                               "model",
		"custom_nodes/ComfyUI-HyperFlow-Flash/example_workflows/hyperflow_i2v_int8.json": graph,
		"custom_nodes/ComfyUI-HyperFlow-Flash/example_workflows/hyperflow_i2v.json":      graph,
		"input/first_frame.png": strings.Repeat("x", 101),
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	block := extractBetween(t, ComfyUIDeployScript, "# Prepare a single verified starter workflow", "\n# Restart background workflow backup")
	cmd := exec.Command("bash", "-eu")
	cmd.Stdin = strings.NewReader(block)
	cmd.Env = append(os.Environ(), "COMFY_RECIPE=h3", "COMFY_DIR="+root, "LOCAL_WF_DIR="+filepath.Join(root, "user/default/workflows"), "H3_VARIANT="+variant, "H3_GGUF_QUANT=Q6_K", "ACTUAL_FL2VA_MODEL="+model)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install H3 workflow: %v\n%s", err, out)
	}
	return root
}

func TestH3WorkflowRoute(t *testing.T) {
	for _, variant := range []string{"flash", "flash_gguf"} {
		t.Run(variant, func(t *testing.T) {
			root := installH3Workflow(t, variant)
			cmd := exec.Command("python3", "-")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "COMFY_RECIPE=h3", "H3_VARIANT="+variant)
			cmd.Stdin = strings.NewReader(`
import asyncio, hashlib, json, os, pathlib, sys
from types import SimpleNamespace as Obj

routes = {}
def get(path):
    return lambda f: routes.setdefault(path, f)
sys.modules['server'] = Obj(PromptServer=Obj(instance=Obj(routes=Obj(get=get))))
sys.modules['aiohttp'] = Obj(web=Obj(json_response=lambda data, **kwargs: Obj(data=data, status=kwargs.get("status", 200))))
sys.modules['nodes'] = Obj(NODE_CLASS_MAPPINGS={"HyperFlowLoader":True,"MiniMaxH3ImageToVideo":True,"LoadImage":True,"SaveVideo":True})
from custom_nodes import ColabToolsH3
route = routes["/colab-tools/h3-workflow"]
def request(**query):
    return asyncio.run(route(Obj(query=query)))
root = pathlib.Path("user/default/workflows")
starter, = root.glob("*.json")
raw = starter.read_bytes()
target = request().data
assert target["kind"] == "starter" and target["name"] == starter.name, target
assert target["variant"] == os.environ["H3_VARIANT"] and target["quant"] == "Q6_K"
assert target["id"] == hashlib.sha256(starter.name.encode()+b"\0"+raw).hexdigest()
assert "workflow" not in target
assert request(id=target["id"]).data["workflow"] == json.loads(raw)
sample = pathlib.Path("input/ColabTools_sample.png")
frame = pathlib.Path("input/first_frame.png")
legacy_graph = json.loads(raw)
legacy_graph["nodes"][2]["widgets_values"][0] = "first_frame.png"
legacy = json.dumps(legacy_graph, ensure_ascii=False, indent=2).encode()
assert legacy != raw
starter.write_bytes(legacy)
frame.unlink()
upgraded = request().data
assert upgraded["kind"] == "starter", upgraded
opened = request(id=upgraded["id"]).data
assert opened["workflow"] == json.loads(raw) and "inputWarning" not in opened
assert starter.read_bytes() == legacy and not frame.exists()
sample_bytes = sample.read_bytes()
frame.write_bytes(sample_bytes)
assert request().data["kind"] == "starter"
custom = sample_bytes[:-1] + bytes([sample_bytes[-1] ^ 1])
frame.write_bytes(custom)
personal = request().data
assert personal["kind"] == "saved" and request(id=upgraded["id"]).status == 404
assert request(id=personal["id"]).data["workflow"] == json.loads(legacy)
assert frame.read_bytes() == custom and starter.read_bytes() == legacy
frame.unlink()
edited = json.loads(legacy)
edited["nodes"][1]["widgets_values"] = ["用户修改的提示词"]
starter.write_text(json.dumps(edited, ensure_ascii=False, indent=2), encoding="utf-8")
personal = request().data
assert personal["kind"] == "saved"
assert request(id=personal["id"]).data["workflow"] == edited
starter.write_bytes(legacy)
other = root / "用户另存.json"
other.write_bytes(legacy)
os.utime(other, (1, 1))
assert request().data["name"] == other.name
assert request().data["kind"] == "saved"
other.unlink()
starter.write_bytes(raw)
old = root / "older.json"
old.write_bytes(raw)
os.utime(old,(1,1))
last = root / "项目" / "镜头 5.json"
last.parent.mkdir()
last.write_bytes(raw)
os.utime(last,(2,2))
for rel, content in {
    "none.json": b'{}',
    "broken.json": b'{',
    "wrong.json": raw.replace(b"minimax_h3_fl2va",b"another_model"),
    "variant.json": raw.replace(b"Q6_K",b"Q8_0").replace(b"int8",b"fp8"),
    "prompt.json": raw.replace(b"HyperFlowLoader",b"Note"),
    "bad-link.json": raw.replace(b'"links": [',b'"links": [42,'),
    "bad-node.json": raw.replace(b'"nodes": [',b'"nodes": [null,'),
    "nan.json": raw.replace(b'"version":',b'"extra": NaN, "version":'),
    "bad-widget.json": raw.replace(b'"id": 2,',b'"id": 2, "widgets_values": false,'),
    "muted.json": raw.replace(b'"id": 1,',b'"id": 1, "mode": 2,'),
    "unrelated.json": raw.replace(b"MiniMaxH3ImageToVideo",b"FooBar"),
    ".private.json": raw,
    "draft.part.123.json": raw,
    "examples/workflow.json": raw,
    "01_H3_原版31B_起步模板.json": raw,
}.items():
    p = root / rel
    p.parent.mkdir(exist_ok=True)
    p.write_bytes(content)
outside = pathlib.Path("external.json").absolute()
outside.write_bytes(raw)
(root / "link.json").symlink_to(outside)
saved = request().data
assert saved["kind"] == "saved" and saved["name"] == "项目/镜头 5.json", saved
assert saved["id"] != target["id"] and request(id=target["id"]).status == 404
assert request(id=saved["id"]).data["workflow"] == json.loads(raw)
last.write_bytes(raw+b" ")
assert request(id=saved["id"]).status == 404
last.unlink()
assert request().data["name"] == old.name
old.unlink()
assert request().data["kind"] == "starter"
assert starter.read_bytes() == raw
registry = sys.modules["nodes"].NODE_CLASS_MAPPINGS
registry.pop("HyperFlowLoader")
assert request().status == 404
registry["HyperFlowLoader"] = True
weight, = pathlib.Path("models/diffusion_models").iterdir()
weight.write_bytes(b"")
assert request().status == 404
weight.write_bytes(b"model")
starter.write_bytes(raw+b" ")
assert request().data["kind"] == "saved"
starter.unlink()
assert request().status == 404
assert request(id="../../external.json").status == 404
`)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("workflows: %v\n%s", err, out)
			}
		})
	}
}

func TestH3WorkflowDeepLink(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	root := installH3Workflow(t, "flash")
	scripts := filepath.Join(root, "custom_nodes", "scripts")
	if err := os.MkdirAll(scripts, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		filepath.Join(root, "package.json"): `{"type":"module"}`,
		filepath.Join(scripts, "app.js"):    "export const app = globalThis.app",
		filepath.Join(scripts, "api.js"):    "export const api = globalThis.api",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(node, "--input-type=module")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(`
import assert from "node:assert/strict"
const id = "a".repeat(64)
const link = "#colab-tools=" + id
const graph = {version:0.4, nodes:[{id:1,type:"HyperFlowINT8Loader"}],links:[]}
let extension, onHashChange, fetched = 0, submitted = 0, saved = 0, fail = false, modify = false
const loaded = [], warnings = []
const active = {isModified:false, path:"workflows/user.json"}
const store = {tabsRestored:false, activeWorkflow:active, saveWorkflow(){saved++}}
const manager = {queueSettings:{mode:"disabled"}, workflow:store, toast:{add(t){warnings.push(t)}}}
globalThis.location = {pathname:"/",search:"?theme=dark",hash:link}
globalThis.history = {state:{test:true},replaceState(state,title,url){
  assert.deepEqual(state,{test:true})
  assert.equal(url,"/?theme=dark")
  location.hash = ""
}}
globalThis.window = {addEventListener(event,fn){if (event==="hashchange") onHashChange=fn}}
globalThis.app = {
  extensionManager:manager,
  registerExtension(ext){extension=ext},
  async loadGraphData(data, clean, restore, name, opts){loaded.push({data,name,opts}); return true},
  queuePrompt(){submitted++}
}
globalThis.api = {async fetchApi(url){
  assert.equal(url,"/colab-tools/h3-workflow?id=" + id)
  fetched++
  if (modify) active.isModified=true
  return {ok:!fail,json:async()=>({id,name:"片段/云端.json",workflow:graph})}
}}
await import("./custom_nodes/ColabToolsH3/web/workflow.js")
extension.setup()
assert.equal(loaded.length,0)
store.tabsRestored = true
await new Promise(resolve=>setTimeout(resolve,200))
assert.equal(loaded.length,1)
assert.deepEqual(loaded[0].data,graph)
assert.equal(loaded[0].opts.newWorkflow,true)
assert.equal(location.hash,"")
async function navigate(hash) {
  location.hash=hash
  onHashChange()
  await new Promise(resolve=>setImmediate(resolve))
}
await navigate("")
await navigate("#a-subgraph-id")
await navigate("#colab-tools=../../workflows/file.json")
assert.equal(fetched,1)
assert.equal(warnings.length,0)
fail = true
await navigate(link)
assert.equal(warnings.length,1)
fail = false
active.isModified = true
await navigate(link)
assert.equal(warnings.length,2)
active.isModified = false
manager.queueSettings.mode = "change"
await navigate(link)
assert.equal(warnings.length,3)
manager.queueSettings.mode = "disabled"
modify = true
await navigate(link)
assert.equal(warnings.length,4)
assert.equal(loaded.length,1)
modify = false
active.isModified = false
await navigate(link)
assert.equal(loaded.length,2)
assert.equal(submitted,0)
assert.equal(saved,0)
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("extension: %v\n%s", err, out)
	}
}
