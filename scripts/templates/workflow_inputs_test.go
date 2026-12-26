package templates

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSavedWorkflowInputs(t *testing.T) {
	runInputScenario(t, `
put(root / "source/custom_nodes/ComfyUI-HyperFlow-Flash/example_workflows/hyperflow_i2v_int8.json", graph("private/portrait.png"))
deploy("source", "0")
put(workflows / "shot.json", graph("项目/首 帧.png"))
put(workflows / "sample.json", graph("ColabTools_sample.png"))
put(workflows / "legacy.json", graph("first_frame.png"))
put(inputs / "项目/首 帧.png", image)
put(inputs / "other.png", image)
put(inputs / "private/portrait.png", image)
put(workflows / "examples/demo.json", graph("other.png"))
put(root / "link.json", graph("other.png"))
(workflows / "link.json").symlink_to(root / "link.json")
flush()
assert not (drive / "inputs").exists()
deploy("source", "1")
flush()
saved = drive / "inputs/项目/首 帧.png"
assert saved.read_bytes() == image
assert not (drive / "inputs/other.png").exists()
assert not (drive / "inputs/private/portrait.png").exists()
assert not (drive / "inputs/ColabTools_sample.png").exists()
assert not (drive / "inputs/first_frame.png").exists()
assert not (drive / "workflows/link.json").exists()
assert not (inputs / "first_frame.png").exists()

def open_saved(name):
    put(workflows / "saved.json", video(name))
    return opened()
assert open_saved("first_frame.png")["inputWarning"]
assert open_saved("ColabTools_sample.png")["inputWarning"]
assert "inputWarning" not in open_saved("项目/首 帧.png")
mtime = saved.stat().st_mtime_ns
flush()
assert saved.stat().st_mtime_ns == mtime
put(drive / "inputs/unrelated.png", image)
put(root / "legacy/input/first_frame.png", image)
deploy("legacy", "1")
flush(False)
assert not (drive / "inputs/first_frame.png").exists()
deploy("destination", "1")
assert (inputs / "项目/首 帧.png").read_bytes() == image
assert not (inputs / "unrelated.png").exists()
put(inputs / "项目/首 帧.png", image+b"different")
deploy("destination", "1")
assert (inputs / "项目/首 帧.png").read_bytes() == image+b"different"
changed = graph("项目/首 帧.png", "first_frame.png")
put(workflows / "shot.json", changed)
put(inputs / "first_frame.png", image)
flush(False)
assert saved.read_bytes() == image
assert (drive / "workflows/shot.json").read_bytes() == changed
assert (drive / "inputs/first_frame.png").read_bytes() == image
deploy("destination", "0")
put(workflows / "another.json", graph("other.png"))
put(inputs / "other.png", image)
flush()
assert not (drive / "inputs/other.png").exists()
deploy("disabled", "0")
assert not (inputs / "项目/首 帧.png").exists()

deploy("source", "1")
assert not (inputs / "first_frame.png").exists(), "local workflow differs from the Drive edit"
deploy("fresh", "1")
assert (inputs / "first_frame.png").read_bytes() == image
outside = root / "outside"
put(outside / "photo.png", image)
put(comfy / "outside/photo.png", image)
(inputs / "file.png").symlink_to(outside / "photo.png")
(inputs / "folder").symlink_to(outside)
(drive / "inputs/link").symlink_to(outside)
put(inputs / "link/new.png", image)
put(inputs / "fake.png", b"plain text")
put(inputs / "video.mp4", b"video")
put(workflows / "bad.json", graph("../outside/photo.png", str(outside / "photo.png"),
                                  "file.png", "folder/photo.png", "link/new.png", "fake.png", "video.mp4"))
flush(False)
assert not (outside / "new.png").exists()
assert not (drive / "inputs/file.png").exists()
assert not (drive / "inputs/folder/photo.png").exists()
assert not (drive / "inputs/fake.png").exists()
assert not (drive / "inputs/video.mp4").exists()
assert not (drive / "outside/photo.png").exists()
`)
}

func TestWorkflowMustMatchBackedUpImage(t *testing.T) {
	for _, mode := range []string{"conflict", "disabled", "tampered", "resaved"} {
		t.Run(mode, func(t *testing.T) {
			runInputScenario(t, `mode = "`+mode+`"
deploy("first", "1")
put(workflows / "saved.json", video("frame.png"))
put(inputs / "frame.png", image)
flush()
recorded = drive / "inputs/frame.png"
assert recorded.read_bytes() == image
deploy("second", "1")
assert (inputs / "frame.png").read_bytes() == image
assert "inputWarning" not in opened()
if mode == "tampered":
    put(recorded, image + b"changed")
else:
    if mode != "conflict":
        deploy("second", "0")
    put(inputs / "frame.png", image + b"new")
    edited = video("frame.png") + (b"" if mode == "resaved" else b"  ")
    put(workflows / "saved.json", edited)
    flush(ok=mode != "conflict")
    assert (drive / "workflows/saved.json").read_bytes() == edited
    assert recorded.read_bytes() == image
deploy("third", "1")
assert not (inputs / "frame.png").exists(), "restored an unrelated image by filename"
assert opened()["inputWarning"]
put(inputs / "frame.png", image)
assert opened()["inputWarning"], "another workflow's image must not count as proof"
flush(False)
deploy("fourth", "1")
assert not (inputs / "frame.png").exists()
`)
		})
	}
}

func TestAnnotatedImageAndInterruptedCopy(t *testing.T) {
	runInputScenario(t, `
import resource
deploy("first", "1")
data = json.loads(video("clipspace/shot.png [input]"))
for i, kind in enumerate(["output", "temp"], 4):
    data["nodes"].append({"id":i,"type":"LoadImage","widgets_values":[kind+".png ["+kind+"]"]})
    put(inputs / (kind+".png"), image)
put(workflows / "saved.json", json.dumps(data).encode())
source = image + bytes(16384)
put(inputs / "clipspace/shot.png", source)
def interrupt_write():
    resource.setrlimit(resource.RLIMIT_FSIZE, (4096,4096))
failure = subprocess.run(["python3", "colab-tools-flush.py"], env=env, capture_output=True, preexec_fn=interrupt_write)
assert failure.returncode and (drive / "workflows/saved.json").exists(), failure
assert not (drive / "inputs/clipspace/shot.png").exists()
flush()
assert (drive / "inputs/clipspace/shot.png").read_bytes() == source
assert not (drive / "inputs/output.png").exists() and not (drive / "inputs/temp.png").exists()
deploy("second", "1")
assert (inputs / "clipspace/shot.png").read_bytes() == source
assert "inputWarning" not in opened()
`)
}

func TestLegacyStarterSampleIsNotAUserInput(t *testing.T) {
	runInputScenario(t, `
import hashlib
put(root / "legacy/input/first_frame.png", image)
put(root / "legacy/input/ColabTools_sample.png", image)
deploy("legacy", "1")
starter = "01_H3_Flash_起步模板.json"
raw = video("first_frame.png")
put(workflows / starter, raw)
put(comfy / "custom_nodes/ColabToolsH3/deployment.json", json.dumps({
    "starter":starter, "legacy_starter_hash":hashlib.sha256(raw).hexdigest()
}).encode())
flush()
assert not (drive / "inputs/first_frame.png").exists()
put(workflows / starter, raw + b" ")
flush(False)
`)
}

func runInputScenario(t *testing.T, scenario string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the Colab sync script uses fcntl")
	}
	for _, tool := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	tmp := t.TempDir()
	script := extractBetween(t, ComfyUIDeployScript, "LOCAL_WF_DIR=\"$COMFY_DIR/user/default/workflows\"", "\n# Restart background workflow backup")
	script = strings.ReplaceAll(script, "/tmp/colab-tools-", tmp+"/colab-tools-")
	if err := os.WriteFile(filepath.Join(tmp, "deploy.sh"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "-")
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(), "HOME="+tmp, "USERPROFILE="+tmp)
	cmd.Stdin = strings.NewReader(`
import asyncio, base64, json, os, pathlib, runpy, subprocess, sys
from types import SimpleNamespace as Obj
root = pathlib.Path.cwd()
drive = root / "drive"
drive.mkdir()
env = dict(os.environ, DRIVE_WORKSPACE_ROOT=str(drive), DRIVE_MOUNT_CHECK=str(drive),
           WF_SYNC_LOCK_FILE=str(root / "lock"), COMFY_RECIPE="h3", H3_VARIANT="flash",
           H3_GGUF_QUANT="Q4_K_M", USE_GOOGLE_DRIVE="1", DRIVE_AVAILABLE="1")
image = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a8tQAAAAASUVORK5CYII=")
def put(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)
def deploy(name, enabled):
    global comfy, workflows, inputs
    comfy = root / name
    workflows = comfy / "user/default/workflows"
    inputs = comfy / "input"
    put(comfy / "models/diffusion_models" / model, b"model")
    env.update(COMFY_DIR=str(comfy))
    subprocess.run(["bash", "-eu", "deploy.sh"], check=True, env=dict(env, BACKUP_WORKFLOW_INPUTS=enabled))
def flush(ok=True):
    result = subprocess.run(["python3", "colab-tools-flush.py"], env=env, capture_output=True, text=True)
    assert (result.returncode == 0) == ok, result
    assert ("FLUSH_OK" in result.stdout) == ok, result
def graph(*paths):
    nodes = [{"type":"LoadImage", "widgets_values":[p,"image"]} for p in paths]
    nodes += [{"type":"Note", "widgets_values":["other.png"]}, {"type":"LoadImage","mode":2,"widgets_values":["other.png"]}]
    return json.dumps({"nodes":nodes}).encode()

model = "h3_fl2va.safetensors"
os.environ["COMFY_RECIPE"] = "h3"
sys.modules["server"] = Obj(PromptServer=Obj(instance=Obj(routes=Obj(get=lambda _: lambda f: f))))
sys.modules["aiohttp"] = Obj(web=Obj(json_response=lambda data, **kwargs: data))
sys.modules["nodes"] = Obj(NODE_CLASS_MAPPINGS={"HyperFlowLoader":True,"MiniMaxH3ImageToVideo":True})
def video(name):
    data = {"version":0.4,"nodes":[{"id":1,"type":"HyperFlowLoader","widgets_values":[model]},
                                 {"id":2,"type":"MiniMaxH3ImageToVideo"},
                                 {"id":3,"type":"LoadImage","widgets_values":[name]}],
            "links":[[1,1,0,2,0,"MODEL"]]}
    return json.dumps(data).encode()
def opened():
    route = runpy.run_path(str(comfy / "custom_nodes/ColabToolsH3/__init__.py"))["workflow"]
    target = asyncio.run(route(Obj(query={})))
    result = asyncio.run(route(Obj(query={"id":target["id"]})))
    assert result["workflow"] == json.loads((workflows / "saved.json").read_bytes())
    return result
` + scenario)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("input backup and restore: %v\n%s", err, out)
	}
}
