#!/usr/bin/env python3
"""下载 Debian bookworm 的 libwebp 运行库并解包到 tools/debroot/<arch>.deb/。

仅使用 Python 标准库；产物属于构建期依赖，不进入应用包。
用法：
    python tools/fetch_debroot.py          # amd64 + arm64
    python tools/fetch_debroot.py amd64    # 只取一个架构
"""

import gzip
import io
import lzma
import os
import sys
import tarfile
import urllib.request

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DEBROOT = os.path.join(ROOT, "tools", "debroot")
BASE = "https://deb.debian.org/debian/"

# bookworm 主仓库的 libwebp 1.2 不含 libsharpyuv；webp 相关包取 backports 的 1.5。
BACKPORT_PACKAGES = ["webp", "libwebp7", "libsharpyuv0", "libwebpmux3", "libwebpdemux2"]

# build.py 的 WANTED_SONAMES 对应的运行时包。
PACKAGES = [
    "webp",
    "libwebp7",
    "libsharpyuv0",
    "libwebpmux3",
    "libwebpdemux2",
    "libpng16-16",
    "libjpeg62-turbo",
    "libtiff6",
    "libgif7",
    "liblzma5",
    "libzstd1",
    "libdeflate0",
    "zlib1g",
    "liblerc4",
    "libjbig0",
    "libstdc++6",
    "libgcc-s1",
]


def log(msg):
    print("  " + msg, flush=True)


def fetch_index(arch, suite):
    url = BASE + "dists/%s/main/binary-%s/Packages.xz" % (suite, arch)
    data = urllib.request.urlopen(url, timeout=180).read()
    return lzma.decompress(data).decode("utf-8")


def parse_index(text):
    out = {}
    for block in text.split("\n\n"):
        name = filename = None
        for line in block.splitlines():
            if line.startswith("Package: "):
                name = line[9:].strip()
            elif line.startswith("Filename: "):
                filename = line[10:].strip()
        if name and filename and name not in out:
            out[name] = filename
    return out


def extract_deb(data, dest):
    """解析 ar 归档，解压 data.tar.* 到 dest。"""
    if data[:8] != b"!<arch>\n":
        raise RuntimeError("不是 ar 归档")
    pos = 8
    while pos + 60 <= len(data):
        header = data[pos:pos + 60]
        name = header[0:16].decode("ascii", "replace").strip().rstrip("/")
        size = int(header[48:58].decode("ascii").strip())
        body = data[pos + 60:pos + 60 + size]
        pos += 60 + size + (size % 2)
        if not name.startswith("data.tar"):
            continue
        if name.endswith(".xz"):
            raw = lzma.decompress(body)
        elif name.endswith(".gz"):
            raw = gzip.decompress(body)
        else:
            raise RuntimeError("不支持的 data.tar 格式: %s" % name)
        os.makedirs(dest, exist_ok=True)
        with tarfile.open(fileobj=io.BytesIO(raw), mode="r:") as tf:
            tf.extractall(dest, filter="data")
        return
    raise RuntimeError("归档中没有 data.tar")


def fetch_arch(arch):
    dest = os.path.join(DEBROOT, arch + ".deb")
    cwebp = os.path.join(dest, "webp", "usr", "bin", "cwebp")
    if os.path.isfile(cwebp):
        log("%s 已就绪，跳过" % arch)
        return
    print("[%s] 下载索引" % arch, flush=True)
    index = parse_index(fetch_index(arch, "bookworm"))
    for suite in ("bookworm-backports",):
        for pkg, filename in parse_index(fetch_index(arch, suite)).items():
            if pkg in BACKPORT_PACKAGES:
                index[pkg] = filename
    os.makedirs(dest, exist_ok=True)
    for pkg in PACKAGES:
        filename = index.get(pkg)
        if not filename:
            raise SystemExit("索引中缺少 %s (%s)" % (pkg, arch))
        data = urllib.request.urlopen(BASE + filename, timeout=180).read()
        extract_deb(data, os.path.join(dest, pkg))
        log("%s (%d KB)" % (pkg, len(data) // 1024))
    if not os.path.isfile(cwebp):
        raise SystemExit("cwebp 未解包成功: %s" % cwebp)


def main():
    arches = sys.argv[1:] or ["amd64", "arm64"]
    for arch in arches:
        fetch_arch(arch)
    print("debroot 完成：", DEBROOT)


if __name__ == "__main__":
    main()
