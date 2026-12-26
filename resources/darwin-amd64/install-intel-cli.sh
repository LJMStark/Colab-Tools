#!/bin/bash
set -euo pipefail
umask 077

if [[ "$(uname -s)/$(uname -m)" != Darwin/x86_64 ]]; then
  echo "此安装程序适用于 Intel Mac。" >&2
  exit 1
fi

data_dir="${XDG_DATA_HOME:-}"
[[ "$data_dir" == /* ]] || data_dir="$HOME/.local/share"
root="$data_dir/colab-tools/intel-cli"
entry="$root/bin/colab"
mkdir -p "$root/bin"
if [[ -x "$entry" ]] && "$entry" version; then
  exit 0
fi

# A conda prefix embeds its absolute path. Publish only the CLI link, after
# checking the finished environment, so a failed repair leaves the old link intact.
generation="$(mktemp -d "$root/runtime.XXXXXX")"
prefix="$generation/env"
work="$(mktemp -d "${TMPDIR:-/tmp}/colab-intel.XXXXXX")"
published=false
cleanup() {
  rm -rf "$work"
  if ! $published && [[ "$(readlink "$entry" || true)" != "$prefix/bin/colab" ]]; then
    rm -rf "$generation"
  fi
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

echo "正在下载 Intel Mac 安装工具…"
# Use the original conda-forge archive. The standalone mirror can change
# under the same release tag. Check both the archive and the pinned executable.
curl --fail --silent --show-error --location --retry 2 --max-time 180 \
  https://conda.anaconda.org/conda-forge/osx-64/micromamba-2.10.0-0.tar.bz2 \
  -o "$work/micromamba.tar.bz2"
(cd "$work" && echo '17b20c4271d65c030a5c86788f5ca86eb575187209f626edabdb8c6a875c6838  micromamba.tar.bz2' | shasum -a 256 -c -)
tar -xOjf "$work/micromamba.tar.bz2" bin/micromamba > "$work/micromamba"
(cd "$work" && echo '8421462a1ef1df9f7acd114f9e2a24c1332ce4f4e29f44465b4acb44e2755172  micromamba' | shasum -a 256 -c -)
chmod 700 "$work/micromamba"

# PyPI stopped publishing Intel macOS cryptography wheels in 49. conda-forge
# builds current Intel binaries; install Google's CLI itself from PyPI.
echo "正在安装 Python 和 Intel 版登录组件…"
"$work/micromamba" --no-rc create --yes --root-prefix "$work/mamba" --prefix "$prefix" \
  --platform osx-64 --override-channels -c https://conda.anaconda.org/conda-forge \
  'python=3.12' 'cryptography>=50.0.2' pip
crypto_version="$("$prefix/bin/python" -c 'from importlib.metadata import version; print(version("cryptography"))')"
echo "正在安装 Google Colab 工具…"
"$prefix/bin/python" -m pip --isolated install --disable-pip-version-check --no-cache-dir \
  --only-binary=:all: --index-url https://pypi.org/simple "cryptography==$crypto_version" google-colab-cli
"$prefix/bin/colab" version
ln -s "$prefix/bin/colab" "$generation/colab.link"
mv -fh "$generation/colab.link" "$entry"
published=true
