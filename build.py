#!/usr/bin/env python3
"""构建飞牛 fnOS 应用包 (.fpk)。

用法：
    python build.py            # 构建 x86 + arm 两个包
    python build.py x86        # 只构建 x86
"""

import os
import shutil
import struct
import subprocess
import sys

ROOT = os.path.dirname(os.path.abspath(__file__))
TOOLS = os.path.join(ROOT, "tools")
SRC = os.path.join(ROOT, "src")
PKG = os.path.join(ROOT, "pkg")
BUILD = os.path.join(ROOT, "build")
DIST = os.path.join(ROOT, "dist")
DEBROOT = os.path.join(TOOLS, "debroot")
def _tool(local_path, name):
    """优先使用 tools/ 内自带工具，缺失时回退到 PATH（便于 CI 与本机 Go 工具链）。"""
    return local_path if os.path.isfile(local_path) else (shutil.which(name) or local_path)


GO = _tool(os.path.join(TOOLS, "go", "bin", "go.exe" if os.name == "nt" else "go"), "go")
FNPACK = _tool(os.path.join(TOOLS, "fnpack.exe" if os.name == "nt" else "fnpack"), "fnpack")

# CI 没有开发者证书，默认打无签名包；有证书时可置空并用 fnpack cert import。
FNPACK_EXTRA_ARGS = [a for a in os.environ.get("FNPACK_EXTRA_ARGS", "--nosign").split() if a]

VERSION = "1.0.1"
MAINTAINER = "fnOS 社区"

TARGETS = {
    "x86": {
        "goarch": "amd64",
        "bindir": "linux-amd64",
        "triple": "x86_64-linux-gnu",
    },
    "arm": {
        "goarch": "arm64",
        "bindir": "linux-arm64",
        "triple": "aarch64-linux-gnu",
    },
}

# 系统基础库，不需要随包携带。
BASE_LIBS = {
    "libc.so.6", "libm.so.6", "libpthread.so.0", "libdl.so.2",
    "librt.so.1", "libresolv.so.2", "ld-linux-x86-64.so.2",
    "ld-linux-aarch64.so.1",
}

# 需要随包携带的库（SONAME）。构建时会校验依赖闭包。
WANTED_SONAMES = [
    "libwebp.so.7",
    "libsharpyuv.so.0",
    "libwebpmux.so.3",
    "libwebpdemux.so.2",
    "libpng16.so.16",
    "libjpeg.so.62",
    "libtiff.so.6",
    "libgif.so.7",
    "liblzma.so.5",
    "libzstd.so.1",
    "libdeflate.so.0",
    "libz.so.1",
    "libLerc.so.4",
    "libjbig.so.0",
    "libstdc++.so.6",
    "libgcc_s.so.1",
]


def log(msg):
    print("  " + msg, flush=True)


def elf_info(path):
    """返回 (needed 列表, soname)。"""
    data = open(path, "rb").read()
    if data[:4] != b"\x7fELF":
        return [], None
    is64 = data[4] == 2
    end = "<" if data[5] == 1 else ">"
    if is64:
        shoff = struct.unpack_from(end + "Q", data, 0x28)[0]
        shentsize = struct.unpack_from(end + "H", data, 0x3A)[0]
        shnum = struct.unpack_from(end + "H", data, 0x3C)[0]
    else:
        shoff = struct.unpack_from(end + "I", data, 0x20)[0]
        shentsize = struct.unpack_from(end + "H", data, 0x2E)[0]
        shnum = struct.unpack_from(end + "H", data, 0x30)[0]
    secs = []
    for i in range(shnum):
        off = shoff + i * shentsize
        if is64:
            name, typ, flags, addr, offset, size, link, info, align, entsize = struct.unpack_from(
                end + "IIQQQQIIQQ", data, off)
        else:
            name, typ, flags, addr, offset, size, link, info, align, entsize = struct.unpack_from(
                end + "IIIIIIIIII", data, off)
        secs.append({"name": name, "typ": typ, "offset": offset, "size": size})
    strtab = next(s for s in secs if s["typ"] == 3)

    def sname(o):
        start = strtab["offset"] + o
        return data[start:data.index(b"\0", start)].decode("utf-8", "replace")

    needed, soname = [], None
    for s in secs:
        if s["typ"] != 6:
            continue
        entsz = 16 if is64 else 8
        for p in range(s["offset"], s["offset"] + s["size"], entsz):
            if is64:
                tag, val = struct.unpack_from(end + "qQ", data, p)
            else:
                tag, val = struct.unpack_from(end + "iI", data, p)
            if tag == 0:
                break
            if tag == 1:
                needed.append(sname(val))
            elif tag == 14:
                soname = sname(val)
    return needed, soname


def collect_libs(arch):
    """从 debroot 中按 SONAME 收集共享库。"""
    root = os.path.join(DEBROOT, arch + ".deb")
    found = {}
    for dirpath, _dirnames, filenames in os.walk(root):
        for fn in filenames:
            if ".so" not in fn:
                continue
            full = os.path.join(dirpath, fn)
            if not os.path.isfile(full):
                continue
            try:
                _needed, soname = elf_info(full)
            except Exception:
                continue
            if soname:
                found[soname] = full
    return found


def verify_closure(libs, binaries):
    problems = []
    for name, path in list(libs.items()) + [(os.path.basename(b), b) for b in binaries]:
        needed, _ = elf_info(path)
        for n in needed:
            if n in BASE_LIBS or n in libs:
                continue
            problems.append("%s 需要 %s" % (name, n))
    return problems


def go_build(goarch, out):
    env = dict(os.environ)
    env.update({
        "GOOS": "linux",
        "GOARCH": goarch,
        "CGO_ENABLED": "0",
        "GO111MODULE": "on",
        "GOCACHE": os.path.join(TOOLS, "gocache"),
        "GOPATH": os.path.join(TOOLS, "gopath"),
        "GOFLAGS": "-trimpath",
    })
    cmd = [GO, "build", "-ldflags", "-s -w -buildid=", "-o", out, "."]
    subprocess.run(cmd, cwd=SRC, env=env, check=True)


def stage(target_key):
    t = TARGETS[target_key]
    stage_dir = os.path.join(BUILD, "stage-" + target_key)
    if os.path.isdir(stage_dir):
        shutil.rmtree(stage_dir)

    # 1. 复制应用骨架
    for item in ("cmd", "config", "app", "wizard"):
        src = os.path.join(PKG, item)
        dst = os.path.join(stage_dir, item)
        if item == "app":
            os.makedirs(os.path.join(dst, "ui", "images"), exist_ok=True)
            shutil.copy2(os.path.join(src, "ui", "config"), os.path.join(dst, "ui", "config"))
            for img in ("icon_64.png", "icon_256.png"):
                shutil.copy2(os.path.join(src, "ui", "images", img),
                             os.path.join(dst, "ui", "images", img))
        else:
            shutil.copytree(src, dst)
    for icon in ("ICON.PNG", "ICON_256.PNG"):
        shutil.copy2(os.path.join(PKG, icon), os.path.join(stage_dir, icon))

    # 2. manifest
    tpl = open(os.path.join(PKG, "manifest.tpl"), encoding="utf-8").read()
    manifest = (tpl.replace("@PLATFORM@", target_key)
                   .replace("@MAINTAINER@", MAINTAINER))
    with open(os.path.join(stage_dir, "manifest"), "w", encoding="utf-8", newline="\n") as f:
        f.write(manifest)

    # 3. 运行文件
    bindir = os.path.join(stage_dir, "app", "bin", t["bindir"])
    os.makedirs(os.path.join(bindir, "lib"), exist_ok=True)
    binary = os.path.join(bindir, "webp-converter")
    go_build(t["goarch"], binary)
    log("编译完成 %s (%d KB)" % (os.path.basename(binary), os.path.getsize(binary) // 1024))

    deb_arch = "amd64" if target_key == "x86" else "arm64"
    libs = collect_libs(deb_arch)
    for tool in ("cwebp", "gif2webp"):
        src = os.path.join(DEBROOT, deb_arch + ".deb", "webp", "usr", "bin", tool)
        if not os.path.isfile(src):
            raise SystemExit("缺少 %s" % src)
        shutil.copy2(src, os.path.join(bindir, tool))

    missing = [s for s in WANTED_SONAMES if s not in libs]
    if missing:
        raise SystemExit("缺少共享库: %s" % ", ".join(missing))

    for soname in WANTED_SONAMES:
        shutil.copy2(libs[soname], os.path.join(bindir, "lib", soname))

    problems = verify_closure(
        {s: os.path.join(bindir, "lib", s) for s in WANTED_SONAMES},
        [os.path.join(bindir, "cwebp"), os.path.join(bindir, "gif2webp")],
    )
    if problems:
        raise SystemExit("依赖不完整:\n  " + "\n  ".join(problems))
    log("运行文件与 %d 个依赖库已就位" % len(WANTED_SONAMES))
    return stage_dir


def build_fpk(target_key, stage_dir):
    os.makedirs(DIST, exist_ok=True)
    subprocess.run([FNPACK, "build"] + FNPACK_EXTRA_ARGS + ["--directory", stage_dir], cwd=DIST, check=True)
    src = os.path.join(DIST, "webpconverter.fpk")
    dst = os.path.join(DIST, "webpconverter_%s_%s.fpk" % (VERSION, target_key))
    if os.path.exists(src):
        if os.path.exists(dst):
            os.remove(dst)
        os.rename(src, dst)
    return dst


def main():
    keys = sys.argv[1:] or ["x86", "arm"]
    print("构建 WebP 批量转换 %s" % VERSION)
    results = []
    for key in keys:
        if key not in TARGETS:
            raise SystemExit("未知目标: %s" % key)
        print("[%s]" % key)
        stage_dir = stage(key)
        fpk = build_fpk(key, stage_dir)
        size = os.path.getsize(fpk)
        log("生成 %s (%.2f MB)" % (os.path.basename(fpk), size / 1048576.0))
        results.append(fpk)
    print("\n完成：")
    for r in results:
        print("  " + r)


if __name__ == "__main__":
    main()
