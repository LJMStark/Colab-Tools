#!/usr/bin/env bash
# Colab Tools Built-in & Reference Remote Script — OpenAI/Anthropic-Compatible LLM Proxy (llama.cpp + authenticated cloudflared)
# Works out of the box with zero manual Drive upload, and automatically caches binaries/models on Google Drive when mounted.
# Override any setting via env vars: HF_REPO, MODEL_ALIAS, FORCE_MODEL_FILE, FORCE_CTX, SAMPLING_ARGS, AUTO_REPAIR_LORA, LLAMA_TAG, CLOUDFLARED_VER, LLAMA_PORT.
set -euo pipefail

LOCK_FILE="/tmp/colab-tools-llm.lock"
exec 9>"$LOCK_FILE"
if ! flock -n 9; then
  echo "[ERROR] 已有另一个大模型启动进程正在运行" >&2
  exit 1
fi

USE_GOOGLE_DRIVE="${USE_GOOGLE_DRIVE:-1}"
DRIVE_ROOT="${DRIVE_ROOT:-/content/drive/MyDrive/colab-llm}"
BIN_DIR="/content/bin"
MODEL_DIR="/content/models"
HF_REPO="${HF_REPO:-bartowski/Qwen2.5-14B-Instruct-GGUF}"
LLAMA_TAG="${LLAMA_TAG:-b13171}"
CLOUDFLARED_VER="${CLOUDFLARED_VER:-2026.11.2}"
PORT="${LLAMA_PORT:-18080}"
ALIAS="${MODEL_ALIAS:-qwen2.5-14b}"
AUTO_REPAIR_LORA="${AUTO_REPAIR_LORA:-0}"
HF_REVISION=main
if [ "$HF_REPO" = "AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF" ] && [ "$AUTO_REPAIR_LORA" = 1 ]; then
  # v1.8 and v6 share filenames. Never pair an older cached shard with the v6 adapter.
  HF_REVISION=4facfd43a2c7e86ceca5197a7a20f86cee0939b5
fi
export HF_REVISION
MODEL_DIR="$MODEL_DIR/$HF_REPO/$HF_REVISION"
DRIVE_MODELS="$DRIVE_ROOT/models/$HF_REPO/$HF_REVISION"

STATUS_FILE="/tmp/colab-tools-status.json"
LLAMA_PID_FILE="/tmp/colab-tools-llama.pid"
TUNNEL_PID_FILE="/tmp/colab-tools-cloudflared.pid"
LOCAL_KEY_FILE="/tmp/colab-tools-api-key.txt"
WORK_TMP="$(mktemp -d /tmp/colab-tools-work.XXXXXX)"
CLEANUP_ON_FAIL=1
LAUNCHED_LLAMA_PID=""
LAUNCHED_CF_PID=""

stop_managed_pid() {
  local pid_file="$1"
  local expected_comm="$2"
  if [ -f "$pid_file" ]; then
    local pid
    pid=$(cat "$pid_file" 2>/dev/null || true)
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
      local comm
      comm=$(ps -p "$pid" -o comm= 2>/dev/null | tr -d " " || true)
      if [ "$comm" = "$expected_comm" ]; then
        kill "$pid" 2>/dev/null || true
        for _ in 1 2 3 4 5; do
          kill -0 "$pid" 2>/dev/null || break
          sleep 0.5
        done
        kill -9 "$pid" 2>/dev/null || true
      fi
    fi
    rm -f "$pid_file"
  fi
}

cleanup_on_exit() {
  rm -rf "$WORK_TMP"
  if [ "$CLEANUP_ON_FAIL" = "1" ]; then
    if [ -n "$LAUNCHED_CF_PID" ]; then
      stop_managed_pid "$TUNNEL_PID_FILE" "cloudflared"
    fi
    if [ -n "$LAUNCHED_LLAMA_PID" ]; then
      stop_managed_pid "$LLAMA_PID_FILE" "llama-server"
    fi
  fi
}
trap cleanup_on_exit EXIT

DRIVE_AVAILABLE=0
if [ "$USE_GOOGLE_DRIVE" = "1" ] && [ -d "/content/drive/MyDrive" ]; then
  DRIVE_AVAILABLE=1
  mkdir -p "$DRIVE_ROOT/bin" "$DRIVE_MODELS" "$DRIVE_ROOT/scripts"
fi
mkdir -p "$BIN_DIR" "$MODEL_DIR"

# Gently stop any previously running ComfyUI process & workflow sync daemon when switching modes in-place (verify /proc/<pid>/cmdline)
if [ -f /tmp/colab-tools-wf-sync.pid ]; then
  old_wf_pid=$(cat /tmp/colab-tools-wf-sync.pid 2>/dev/null || true)
  if [ -n "$old_wf_pid" ] && [ -r "/proc/${old_wf_pid}/cmdline" ] && tr '\0' ' ' < "/proc/${old_wf_pid}/cmdline" | grep -q "colab-tools-wf-sync.py"; then
    kill "$old_wf_pid" 2>/dev/null || true
  fi
  rm -f /tmp/colab-tools-wf-sync.pid
fi
pkill -TERM -f '/content/ComfyUI/main.py' 2>/dev/null || true

write_status() {
  local label="$1"
  local val="$2"
  local unit="$3"
  local ratio="$4"
  local busy="$5"
  local detail="$6"
  local ui_url="${7:-}"
  python3 - "$STATUS_FILE" "$ALIAS" "$PORT" "$label" "$val" "$unit" "$ratio" "$busy" "$detail" "$ui_url" <<'PY' || true
import json, pathlib, sys
dst, name, port_s, label, val, unit, ratio_s, busy_s, detail, ui_url = sys.argv[1:]
payload = {
    "kind": "llm",
    "name": name,
    "port": int(port_s),
    "metric_label": label,
    "metric_value": val,
    "metric_unit": unit,
    "metric_ratio": max(0.0, min(1.0, float(ratio_s))),
    "detail": detail,
    "ui_url": ui_url,
}
if busy_s == "true":
    payload["busy"] = True
elif busy_s == "false":
    payload["busy"] = False
tmp = pathlib.Path(dst + ".tmp")
tmp.write_text(json.dumps(payload, ensure_ascii=False))
tmp.replace(dst)
PY
}

on_err() {
  local line="$1"
  echo "[error] deploy failed on line $line" >&2
  write_status "部署中断" "失败" "" "0.0" "false" "实例仍在计费。请查看日志后重新部署，或关机。" ""
}
trap 'on_err $LINENO' ERR

generate_api_key() {
  local rand_hex=""
  if command -v openssl >/dev/null 2>&1; then
    rand_hex="$(openssl rand -hex 24 2>/dev/null || true)"
  fi
  if [ "${#rand_hex}" -lt 32 ]; then
    rand_hex="$(python3 -c 'import secrets; print(secrets.token_hex(24))')"
  fi
  if [ "${#rand_hex}" -lt 32 ]; then
    echo "[ERROR] failed to generate cryptographically random API key" >&2
    exit 1
  fi
  printf 'sk-colab-%s\n' "$rand_hex"
}

rm -f /tmp/public_url.txt /tmp/llama-server.meta
write_status "准备运行环境" "20%" "" "0.20" "true" "正在准备模型运行环境…"
BUNDLE="$DRIVE_ROOT/bin/llama-${LLAMA_TAG}-cuda128-bundle.tar.gz"
if [ ! -f "$BIN_DIR/.llama-tag-${LLAMA_TAG}" ] || [ ! -x "$BIN_DIR/llama-server" ] || [ ! -x "$BIN_DIR/cloudflared" ]; then
  rm -f "$BIN_DIR"/.llama-tag-*
  if [ "$DRIVE_AVAILABLE" = "1" ] && [ -f "$BUNDLE" ] && tar -tzf "$BUNDLE" >/dev/null 2>&1; then
    echo "[boot] Restoring verified binaries (${LLAMA_TAG}) from Google Drive..."
    tar -xzf "$BUNDLE" -C "$BIN_DIR"
  else
    echo "[boot] Downloading llama.cpp ${LLAMA_TAG} CUDA 12.8 & cloudflared ${CLOUDFLARED_VER}..."
    mkdir -p "$WORK_TMP/extract"
    LLAMA_BASE="https://github.com/ggml-org/llama.cpp/releases/download/${LLAMA_TAG}"
    curl -fSL --retry 3 -o "$WORK_TMP/llama.tar.gz" "${LLAMA_BASE}/llama-${LLAMA_TAG}-bin-ubuntu-cuda-12.8-x64.tar.gz"
    curl -fSL --retry 3 -o "$WORK_TMP/cudart.tar.gz" "${LLAMA_BASE}/cudart-llama-${LLAMA_TAG}-bin-ubuntu-cuda-12.8-x64.tar.gz"
    tar -xzf "$WORK_TMP/llama.tar.gz" -C "$WORK_TMP/extract"
    tar -xzf "$WORK_TMP/cudart.tar.gz" -C "$WORK_TMP/extract"
    cp -a "$WORK_TMP/extract/llama-${LLAMA_TAG}/"* "$BIN_DIR/"
    cp -a "$WORK_TMP/extract/cudart-"*/* "$BIN_DIR/"
    curl -fSL --retry 3 -o "$WORK_TMP/cloudflared" \
      "https://github.com/cloudflare/cloudflared/releases/download/${CLOUDFLARED_VER}/cloudflared-linux-amd64" && mv "$WORK_TMP/cloudflared" "$BIN_DIR/cloudflared"
    chmod +x "$BIN_DIR/llama-server" "$BIN_DIR/cloudflared"
    touch "$BIN_DIR/.llama-tag-${LLAMA_TAG}"
    if [ "$DRIVE_AVAILABLE" = "1" ]; then
      tar -czf "$WORK_TMP/bundle.tar.gz" -C "$BIN_DIR" .
      tar -tzf "$WORK_TMP/bundle.tar.gz" >/dev/null
      mv "$WORK_TMP/bundle.tar.gz" "${BUNDLE}.tmp" && mv "${BUNDLE}.tmp" "$BUNDLE"
    fi
  fi
  chmod +x "$BIN_DIR/llama-server" "$BIN_DIR/cloudflared"
  touch "$BIN_DIR/.llama-tag-${LLAMA_TAG}"
fi

export LD_LIBRARY_PATH="$BIN_DIR:/usr/lib64-nvidia:/usr/local/nvidia/lib64:/usr/local/cuda/lib64:${LD_LIBRARY_PATH:-}"

GPU_NAME=$(nvidia-smi --query-gpu=name --format=csv,noheader | head -1)
VRAM_MB=$(nvidia-smi --query-gpu=memory.total --format=csv,noheader,nounits | head -1 | tr -d " ")
echo "[gpu] Detected: $GPU_NAME (${VRAM_MB} MiB)"
if [ -n "${COLAB_ALLOCATED_GPU:-}" ] || [ -n "${COLAB_MATCHED_RULE_ID:-}" ]; then
  echo "[profile] Allocated=${COLAB_ALLOCATED_GPU:-$GPU_NAME} Rule=${COLAB_MATCHED_RULE_ID:-default} Repo=${HF_REPO} Alias=${ALIAS}"
fi

# Validate optional explicit FORCE_MODEL_FILE before passing to model resolver
VALID_FORCE_FILE=""
if [ -n "${FORCE_MODEL_FILE:-}" ]; then
  if [[ "$FORCE_MODEL_FILE" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*\.gguf$ ]] && [[ "$FORCE_MODEL_FILE" != *".."* ]]; then
    VALID_FORCE_FILE="$FORCE_MODEL_FILE"
  else
    echo "[warn] Ignoring invalid FORCE_MODEL_FILE=$FORCE_MODEL_FILE"
  fi
fi

# Resolve single-file or multi-shard GGUF (including Qwen4 PLE shard sets & optional Repair LoRA) fitting GPU VRAM budget
MODEL_PLAN="$(python3 - "$HF_REPO" "$VRAM_MB" "$VALID_FORCE_FILE" "$AUTO_REPAIR_LORA" "$MODEL_DIR" "$DRIVE_MODELS" "$DRIVE_AVAILABLE" <<'PY'
import json, os, pathlib, re, sys, urllib.request

repo, vram_s, force_file, auto_lora_s, local_dir, drive_dir, drive_avail_s = sys.argv[1:]
vram_mb = int(vram_s or "16000")
auto_lora = auto_lora_s == "1"
shard_re = re.compile(r"^(.*)-(\d{5})-of-(\d{5})\.gguf$", re.I)

# Fast offline path when user explicitly forced a non-sharded file already cached locally or on Drive
if force_file and not auto_lora and not shard_re.match(force_file):
    local_p = pathlib.Path(local_dir) / force_file
    drive_p = pathlib.Path(drive_dir) / force_file
    if local_p.is_file() or (drive_avail_s == "1" and drive_p.is_file()):
        is_q4 = "1" if "qwen4" in (repo + "/" + force_file).lower() else "0"
        print(json.dumps({"primary": force_file, "shards": [force_file], "lora": "", "qwen4": is_q4}))
        raise SystemExit(0)

revision = os.environ.get("HF_REVISION", "main")
url = f"https://huggingface.co/api/models/{repo}/revision/{revision}?blobs=true"
req = urllib.request.Request(url, headers={"User-Agent": "Colab-Tools/0.3"})
with urllib.request.urlopen(req, timeout=25) as resp:
    doc = json.loads(resp.read().decode("utf-8"))

siblings = [s for s in doc.get("siblings", []) if isinstance(s, dict) and str(s.get("rfilename", "")).lower().endswith(".gguf")]
size_map = {str(s.get("rfilename", "")): int(s.get("size") or 0) for s in siblings}

# Optional Repair LoRA discovery (e.g. Qwen4-35B-A3B-Uncensored-Repair-LoRA.gguf)
lora_file = ""
if auto_lora:
    lora_file = "Qwen4-35B-A3B-Uncensored-Repair-LoRA.gguf"
    if not size_map.get(lora_file):
        raise SystemExit("missing Qwen4 v6 Repair LoRA")
    size_map = {fn: size for fn, size in size_map.items()
                if "/" not in fn and fn.startswith("Qwen4-35B-A3B-Uncensored-") and shard_re.match(fn)}

if force_file:
    matched = next((fn for fn in size_map if fn == force_file or os.path.basename(fn) == force_file), None)
    if not matched:
        raise SystemExit("requested GGUF not found: " + force_file)
    m = shard_re.match(matched)
    shards = [matched]
    if m:
        prefix, _, total_s = m.group(1), int(m.group(2)), int(m.group(3))
        cand_shards = [f"{prefix}-{i:05d}-of-{total_s:05d}.gguf" for i in range(1, total_s + 1)]
        if not all(cs in size_map for cs in cand_shards):
            raise SystemExit("incomplete GGUF shard set")
        shards = cand_shards
        matched = cand_shards[0]
    is_q4 = "1" if "qwen4" in (repo + "/" + matched).lower() else "0"
    print(json.dumps({"primary": matched, "shards": shards, "lora": lora_file, "qwen4": is_q4}))
    raise SystemExit(0)

def is_aux_file(fn: str) -> bool:
    base = os.path.basename(fn).lower()
    low = fn.lower()
    if any(k in base for k in ("mmproj", "imatrix", "lora", "denseonly")) or base.startswith("mtp-") or base.startswith("mtp_"):
        return True
    if any(low.startswith(p) for p in ("engram/", "dflash", "mtp/", "lora/")):
        return True
    return False

def is_legacy_subdir(fn: str) -> bool:
    low = fn.lower()
    return any(low.startswith(p) for p in ("v1/", "v2/", "recompute-", "bf16/", "fp8/", "nvfp4/"))

valid_files = [fn for fn in size_map if not is_aux_file(fn)]
modern_files = [fn for fn in valid_files if not is_legacy_subdir(fn)]
pool = modern_files if modern_files else valid_files

# Prefer root-level GGUFs when root already hosts model weights
root_pool = [fn for fn in pool if "/" not in fn]
if root_pool:
    pool = root_pool

candidates = []
shard_groups = {}
for fn in sorted(pool):
    m = shard_re.match(fn)
    if m:
        prefix, idx, total = m.group(1), int(m.group(2)), int(m.group(3))
        shard_groups.setdefault((prefix, total), {})[idx] = fn
    else:
        sz = size_map.get(fn, 0)
        if sz == 0 or sz >= 50 * 1024 * 1024:
            is_q4 = "qwen4" in (repo + "/" + fn).lower()
            candidates.append({"primary": fn, "shards": [fn], "gpu_bytes": sz, "qwen4": is_q4})

for (prefix, total), parts in sorted(shard_groups.items()):
    if total > 0 and set(parts) == set(range(1, total + 1)):
        ordered = [parts[i] for i in range(1, total + 1)]
        is_q4 = "qwen4" in (repo + "/" + ordered[0]).lower()
        # Qwen4 2-shard GGUFs place main weights in shard 1 and the >10GB PLE n-gram table in shard 2 (host lazy-mmap)
        gpu_bytes = size_map[ordered[0]] if (auto_lora and total == 2) else sum(size_map[x] for x in ordered)
        candidates.append({"primary": ordered[0], "shards": ordered, "gpu_bytes": gpu_bytes, "qwen4": is_q4})

if not candidates:
    raise SystemExit("no usable .gguf weights found in repo " + repo)

# Filter by GPU VRAM budget (reserve ~16% for KV cache & CUDA runtime) when blob sizes are known
budget_bytes = int(max(4.0, (vram_mb / 1024.0) * 0.84) * (1024 ** 3))
sized = [c for c in candidates if c["gpu_bytes"] > 0]
if sized:
    fitting = [c for c in sized if c["gpu_bytes"] <= budget_bytes]
    if not fitting and auto_lora:
        raise SystemExit("insufficient GPU memory for Qwen4")
    active = fitting if fitting else [min(sized, key=lambda c: c["gpu_bytes"])]
else:
    active = candidates

if vram_mb >= 70000:
    prefs = ("q8_0", "q8_k_xl", "q6_k_xl", "q6_k_l", "q6_k", "q5_k_xl", "q5_k_m", "q4_k_xl", "q4_k_m")
elif vram_mb >= 36000:
    prefs = ("q6_k", "q5_k_xl", "q5_k_m", "q4_k_xl", "q4_k_m", "iq4_xs", "iq4_nl", "q4_k_s", "q8_0")
elif vram_mb >= 20000:
    prefs = ("q6_k", "q5_k_m", "q4_k_xl", "q4_k_m", "iq4_xs", "q4_k_s", "iq3_s", "q3_k_xl", "q3_k_m", "iq3_m")
else:
    prefs = ("q4_k_m", "iq4_xs", "q4_k_s", "q3_k_m", "iq3_s", "iq3_xxs", "q2_k_xl", "q2_k", "iq2_xs", "iq2_xxs")

chosen = next((c for p in prefs for c in active if p in c["primary"].lower()), active[0])
print(json.dumps({
    "primary": chosen["primary"],
    "shards": chosen["shards"],
    "lora": lora_file,
    "qwen4": "1" if chosen["qwen4"] else "0",
}))
PY
)"

MODEL_FILE="$(python3 -c 'import json, sys; print(json.loads(sys.argv[1])["primary"])' "$MODEL_PLAN")"
IS_QWEN4="$(python3 -c 'import json, sys; print(json.loads(sys.argv[1])["qwen4"])' "$MODEL_PLAN")"
LORA_REL="$(python3 -c 'import json, sys; print(json.loads(sys.argv[1])["lora"])' "$MODEL_PLAN")"
mapfile -t MODEL_SHARDS < <(python3 -c 'import json, sys; [print(s) for s in json.loads(sys.argv[1])["shards"]]' "$MODEL_PLAN")

if [ -n "${FORCE_CTX:-}" ] && [[ "$FORCE_CTX" =~ ^[0-9]+:[a-z0-9_]+([[:space:]]+[0-9]+:[a-z0-9_]+)*$ ]]; then
  CTX_CANDIDATES="$FORCE_CTX"
elif [ "$VRAM_MB" -ge 70000 ]; then
  CTX_CANDIDATES="131072:q8_0 65536:q8_0 32768:q8_0"
elif [ "$VRAM_MB" -ge 36000 ]; then
  CTX_CANDIDATES="131072:q8_0 65536:q8_0 65536:q4_0 32768:q8_0"
elif [ "$VRAM_MB" -ge 20000 ]; then
  CTX_CANDIDATES="65536:q8_0 65536:q4_0 32768:q4_0 16384:q4_0"
else
  CTX_CANDIDATES="32768:q4_0 16384:q4_0 8192:q4_0"
fi

fetch_hf_artifact() {
  local rel_path="$1"
  local base_name
  base_name="$(basename -- "$rel_path")"
  local local_dst="$MODEL_DIR/$base_name"
  local drive_dst="$DRIVE_MODELS/$base_name"
  if [ ! -f "$local_dst" ]; then
    if [ "$DRIVE_AVAILABLE" = "1" ] && [ -f "$drive_dst" ]; then
      echo "[model] Copying $base_name from Drive to local NVMe..."
      cp "$drive_dst" "${local_dst}.tmp"
      mv "${local_dst}.tmp" "$local_dst"
    else
      echo "[model] Downloading $rel_path from HuggingFace ($HF_REPO)..."
      curl -fSL --retry 3 -o "${local_dst}.tmp" "https://huggingface.co/${HF_REPO}/resolve/${HF_REVISION}/${rel_path}"
      mv "${local_dst}.tmp" "$local_dst"
      if [ "$DRIVE_AVAILABLE" = "1" ]; then
        (cp "$local_dst" "${drive_dst}.tmp" && mv "${drive_dst}.tmp" "$drive_dst") 9>&- >>/tmp/drive-cache.log 2>&1 &
      fi
    fi
  fi
}

MODEL_BASENAME="$(basename -- "$MODEL_FILE")"
LOCAL_MODEL="$MODEL_DIR/$MODEL_BASENAME"
SHARD_TOTAL="${#MODEL_SHARDS[@]}"
SHARD_IDX=0
for SHARD_REL in "${MODEL_SHARDS[@]}"; do
  SHARD_IDX=$((SHARD_IDX + 1))
  SHARD_BASE="$(basename -- "$SHARD_REL")"
  if [ "$SHARD_TOTAL" -gt 1 ]; then
    write_status "下载模型" "50%" "" "0.50" "true" "正在准备第 ${SHARD_IDX} 个文件，共 ${SHARD_TOTAL} 个。"
  else
    write_status "拉取模型权重" "50%" "$ALIAS" "0.50" "true" "准备 ${SHARD_BASE}…"
  fi
  fetch_hf_artifact "$SHARD_REL"
done

LOCAL_LORA=""
if [ -n "$LORA_REL" ]; then
  fetch_hf_artifact "$LORA_REL"
  LOCAL_LORA="$MODEL_DIR/$(basename -- "$LORA_REL")"
fi

# Generate or reuse bearer API key (persisted on Drive when mounted, mirrored to /tmp with 0600 for fast local fetch)
ensure_key_file() {
  [ -s "$1" ] && return 0
  generate_api_key > "${1}.tmp" && mv "${1}.tmp" "$1" && chmod 600 "$1"
}
umask 077
if [ "$DRIVE_AVAILABLE" = "1" ]; then
  KEY_FILE="$DRIVE_ROOT/api_key.txt"
  ensure_key_file "$KEY_FILE"
  cp "$KEY_FILE" "${LOCAL_KEY_FILE}.tmp" && mv "${LOCAL_KEY_FILE}.tmp" "$LOCAL_KEY_FILE" && chmod 600 "$LOCAL_KEY_FILE"
else
  ensure_key_file "$LOCAL_KEY_FILE"
fi
API_KEY="$(tr -d '[:space:]' < "$LOCAL_KEY_FILE")"
if [ "${#API_KEY}" -lt 24 ]; then
  echo "[ERROR] invalid API key length" >&2
  exit 1
fi

stop_managed_pid "$LLAMA_PID_FILE" "llama-server"
stop_managed_pid "$TUNNEL_PID_FILE" "cloudflared"

EXTRA_LLAMA_ARGS=()
if [ -n "${CHAT_TEMPLATE_FILE:-}" ] && [ -f "$CHAT_TEMPLATE_FILE" ]; then
  EXTRA_LLAMA_ARGS+=(--chat-template-file "$CHAT_TEMPLATE_FILE")
fi
if [ "$IS_QWEN4" = "1" ]; then
  EXTRA_LLAMA_ARGS+=(-ot "per_layer_token_embd=CPU" --load-mode mmap --lazy-mode on --no-warmup)
fi
if [ -n "$LOCAL_LORA" ] && [ -f "$LOCAL_LORA" ]; then
  EXTRA_LLAMA_ARGS+=(--lora "$LOCAL_LORA")
fi
if [ -n "${SAMPLING_ARGS:-}" ]; then
  mapfile -t VALID_SAMPLING < <(python3 - "${SAMPLING_ARGS}" <<'PY'
import re, shlex, sys
num_flags = {"--temp", "--temperature", "--top-p", "--top-k", "--min-p", "--repeat-penalty", "--presence-penalty"}
effort_vals = {"off", "low", "medium", "high", "xhigh"}
num_re = re.compile(r"^-?[0-9]+(?:\.[0-9]+)?$")
tokens = shlex.split(sys.argv[1])
out = []
i = 0
while i + 1 < len(tokens):
    k, v = tokens[i], tokens[i + 1]
    if k in num_flags and num_re.match(v):
        out.extend([k, v])
        i += 2
    elif k == "--reasoning-effort" and v in effort_vals:
        out.extend([k, v])
        i += 2
    else:
        i += 1
for item in out:
    print(item)
PY
  )
  if [ "${#VALID_SAMPLING[@]}" -gt 0 ]; then
    EXTRA_LLAMA_ARGS+=("${VALID_SAMPLING[@]}")
  fi
fi

write_status "启动模型" "80%" "" "0.80" "true" "正在加载模型…"
READY=0
CHOSEN_CTX=0
CHOSEN_KV="q8_0"
for SPEC in $CTX_CANDIDATES; do
  CTX="${SPEC%%:*}"
  KVQ="${SPEC##*:}"
  [ "$KVQ" = "$CTX" ] && KVQ="q8_0"
  echo "[llama] Launching ctx=$CTX kv=$KVQ extra=${EXTRA_LLAMA_ARGS[*]:-none} ..."
  rm -f /tmp/llama-server.log
  setsid env LD_LIBRARY_PATH="$LD_LIBRARY_PATH" \
    "$BIN_DIR/llama-server" \
    -m "$LOCAL_MODEL" \
    --alias "$ALIAS" \
    --host 127.0.0.1 --port "$PORT" \
    --api-key-file "$LOCAL_KEY_FILE" \
    -ngl 99 -fa on --jinja "${EXTRA_LLAMA_ARGS[@]}" \
    -c "$CTX" -np 1 -ctk "$KVQ" -ctv "$KVQ" \
    -b 2048 -ub 512 \
    9>&- > /tmp/llama-server.log 2>&1 < /dev/null &
  SERVER_PID=$!
  LAUNCHED_LLAMA_PID="$SERVER_PID"
  echo "$SERVER_PID" > "$LLAMA_PID_FILE"

  for _ in $(seq 1 75); do
    if ! kill -0 "$SERVER_PID" 2>/dev/null; then
      break
    fi
    if curl -sf "http://127.0.0.1:${PORT}/health" | grep -q "ok"; then
      READY=1
      CHOSEN_CTX="$CTX"
      CHOSEN_KV="$KVQ"
      break 2
    fi
    sleep 2
  done
  stop_managed_pid "$LLAMA_PID_FILE" "llama-server"
  LAUNCHED_LLAMA_PID=""
done

fail_start() {
  echo "[ERROR] $1" >&2
  [ -n "${4:-}" ] && tail -n 25 "$4" >&2
  write_status "部署中断" "失败" "$2" "0.0" "false" "$3" ""
  exit 1
}

if [ "$READY" -ne 1 ]; then
  fail_start "llama-server failed to start" "llama-server" "模型启动失败，请查看日志" /tmp/llama-server.log
fi

# Persist sanitized metadata for telemetry using json.dumps (never includes API_KEY)
python3 - "/tmp/llama-server.meta" "$MODEL_BASENAME" "$CHOSEN_CTX" "$CHOSEN_KV" "$ALIAS" "$PORT" <<'PY'
import json, pathlib, sys
dst, model, ctx_s, kv, alias, port_s = sys.argv[1:]
payload = {"model": model, "ctx": int(ctx_s), "kv": kv, "alias": alias, "port": int(port_s)}
tmp = pathlib.Path(dst + ".tmp")
tmp.write_text(json.dumps(payload, ensure_ascii=False))
tmp.replace(dst)
PY

rm -f /tmp/cloudflared.log /tmp/public_url.txt
setsid "$BIN_DIR/cloudflared" tunnel --url "http://127.0.0.1:${PORT}" --no-autoupdate \
  9>&- > /tmp/cloudflared.log 2>&1 < /dev/null &
LAUNCHED_CF_PID=$!
echo "$LAUNCHED_CF_PID" > "$TUNNEL_PID_FILE"

PUBLIC_URL=""
for _ in $(seq 1 25); do
  PUBLIC_URL=$(grep -oE "https://[a-zA-Z0-9-]+\.trycloudflare\.com" /tmp/cloudflared.log | head -1 || true)
  if [ -n "$PUBLIC_URL" ]; then
    break
  fi
  sleep 1
done

if [ -z "$PUBLIC_URL" ]; then
  fail_start "cloudflared failed to issue a public HTTPS URL" "代理隧道" "未能生成公网 HTTPS 代理地址"
fi

if [ "$AUTO_REPAIR_LORA" = 1 ]; then
  write_status "测试连接" "95%" "" "0.95" "true" "正在检查 Claude Code 能否收到回复…"
  if ! python3 - "$PUBLIC_URL" "$LOCAL_KEY_FILE" "$ALIAS" <<'PY'
import json, pathlib, sys, time, urllib.request, urllib.error
url, key_path, model = sys.argv[1:]
class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None
client = urllib.request.build_opener(NoRedirect)
headers = {"Authorization": "Bearer " + pathlib.Path(key_path).read_text().strip(),
           "anthropic-version": "2023-06-01", "Content-Type": "application/json"}
data = json.dumps({"model": model, "max_tokens": 16, "stream": False,
                   "thinking": {"type": "disabled"},
                   "messages": [{"role": "user", "content": "Reply only OK"}]}).encode()
for attempt in range(6):
    try:
        req = urllib.request.Request(url + "/v1/messages", data=data, headers=headers)
        with client.open(req, timeout=60) as response:
            result = json.load(response)
        if result.get("type") == "message" and any(
            b.get("type") == "text" and b.get("text", "").strip() for b in result.get("content", [])
        ):
            break
        raise SystemExit("Anthropic probe returned no text")
    except urllib.error.HTTPError as err:
        if err.code not in (404, 429, 500, 502, 503, 504, 530):
            raise SystemExit(f"Anthropic probe HTTP {err.code}")
    except (urllib.error.URLError, TimeoutError, ValueError):
        pass
    time.sleep(3)
else:
    raise SystemExit("Anthropic probe timed out")
PY
  then
    fail_start "Anthropic request failed" "" "模型未能回复，实例仍在计费。请重新部署或关机。"
  fi
fi
echo "$PUBLIC_URL" > /tmp/public_url.txt
CLEANUP_ON_FAIL=0
write_status "大模型已就绪" "在线" "${ALIAS}" "1.0" "unset" "API Key 鉴权保护 · ${MODEL_BASENAME}" "$PUBLIC_URL"
echo "GPU=$GPU_NAME"
echo "VRAM=$(nvidia-smi --query-gpu=memory.used,memory.total --format=csv,noheader)"
echo "MODEL=$MODEL_BASENAME"
echo "ALIAS=$ALIAS"
echo "CTX=$CHOSEN_CTX"
echo "PUBLIC_URL=$PUBLIC_URL"
echo "SERVER_READY=1"
