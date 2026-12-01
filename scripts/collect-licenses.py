#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Collect the license of every component in a SecureKVM image.

Writes OUT/index.json and OUT/texts/<sha>.txt (each distinct text once),
read by skvmd for the About page. Sources:
  - SecureKVM itself (LICENSE)
  - the Linux kernel (built outside Buildroot)
  - every Buildroot package in the image, from `make legal-info`
    (manifest.csv and legal-info/licenses/)
  - the Go standard library and every vendored Go module of skvmd

  collect-licenses.py <legal-info dir> <kernel src> <kernel release> <goroot> <toolchain dir> <out dir>
"""
import csv
import hashlib
import json
import os
import re
import shutil
import sys

LEGAL, KSRC, KREL, GOROOT, TOOLCHAIN, OUT = sys.argv[1:7]
SRC = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

shutil.rmtree(OUT, ignore_errors=True)
os.makedirs(os.path.join(OUT, "texts"))
components = []


def add_text(path, name=None):
    """Store a license text once (by content) and return its reference."""
    with open(path, "rb") as f:
        data = f.read()
    digest = hashlib.sha256(data).hexdigest()[:16]
    dst = os.path.join(OUT, "texts", digest + ".txt")
    if not os.path.exists(dst):
        with open(dst, "wb") as f:
            f.write(data)
    return {"name": name or os.path.basename(path), "id": digest}


def short_version(v):
    """Readable versions: git describe output and bare commit hashes are
    shortened ("2.39-74-g198632a05f..." -> "2.39 (git 198632a)")."""
    m = re.match(r"^(.+?)-\d+-g([0-9a-f]{7,})$", v)
    if m:
        return f"{m.group(1)} (git {m.group(2)[:7]})"
    if re.match(r"^[0-9a-f]{20,}$", v):
        return v[:12]
    return v


def add(name, version, license_, source, texts):
    components.append({"name": name, "version": short_version(version), "license": license_,
                       "source": source, "texts": texts})


# SecureKVM
add("SecureKVM", "", "GPL-2.0-only", "SecureKVM build scripts, configuration and skvmd",
    [add_text(os.path.join(SRC, "LICENSE"), "LICENSE")])

# Linux kernel
ktexts = [add_text(os.path.join(KSRC, "COPYING"), "COPYING"),
          add_text(os.path.join(KSRC, "LICENSES/preferred/GPL-2.0"), "GPL-2.0"),
          add_text(os.path.join(KSRC, "LICENSES/exceptions/Linux-syscall-note"), "Linux-syscall-note")]
add("linux", KREL, "GPL-2.0-only WITH Linux-syscall-note",
    "rockchip-linux/kernel develop-6.1 with the RM1PE board files from gl-inet/kernel-6.1 and SecureKVM patches", ktexts)

# The external (Bootlin) toolchain puts glibc and the GCC runtime libraries
# in the image, but Buildroot records no license files for it; the texts
# are in licenses/ and the versions in the toolchain's README.
def toolchain_versions(readme):
    v = {}
    if os.path.isfile(readme):
        for line in open(readme, errors="replace"):
            m = re.match(r"\s+(gcc|glibc)\s+version\s+(\S+)", line)
            if m:
                v[m.group(1)] = m.group(2)
    return v


lic = os.path.join(SRC, "licenses")

# Buildroot packages (target only: manifest.csv, not host-manifest.csv)
with open(os.path.join(LEGAL, "manifest.csv"), newline="") as f:
    for row in csv.DictReader(f):
        pkg, ver = row["PACKAGE"], row["VERSION"]
        if pkg.startswith("toolchain-external"):
            tv = toolchain_versions(os.path.join(TOOLCHAIN, "README.txt"))
            add("glibc", tv.get("glibc", ""), "LGPL-2.1-or-later",
                f"C library from the Bootlin toolchain {ver}",
                [add_text(os.path.join(lic, "LGPL-2.1"), "LGPL-2.1")])
            add("gcc runtime (libgcc_s, libstdc++)", tv.get("gcc", ""),
                "GPL-3.0-or-later WITH GCC-exception-3.1",
                f"GCC runtime libraries from the Bootlin toolchain {ver}",
                [add_text(os.path.join(lic, "GPL-3.0"), "GPL-3.0"),
                 add_text(os.path.join(lic, "GCC-exception-3.1"), "GCC-exception-3.1")])
            continue
        texts = []
        for lf in row.get("LICENSE FILES", "").split():
            for d in (f"{pkg}-{ver}", pkg):
                p = os.path.join(LEGAL, "licenses", d, lf)
                if os.path.isfile(p):
                    texts.append(add_text(p, lf))
                    break
        add(pkg, ver, row["LICENSE"], row.get("SOURCE SITE", ""), texts)

# Go standard library and runtime (linked into skvmd)
gotexts = [add_text(os.path.join(GOROOT, "LICENSE"), "LICENSE")]
if os.path.isfile(os.path.join(GOROOT, "PATENTS")):
    gotexts.append(add_text(os.path.join(GOROOT, "PATENTS"), "PATENTS"))
with open(os.path.join(GOROOT, "VERSION")) as f:
    gover = f.readline().strip()
add("go", gover, "BSD-3-Clause", "Go standard library and runtime", gotexts)


def spdx_guess(text):
    t = " ".join(text.split())
    if "Apache License" in t and "Version 2.0" in t:
        return "Apache-2.0"
    if "Permission is hereby granted, free of charge" in t:
        return "MIT"
    if "Redistribution and use in source and binary forms" in t:
        return "BSD-3-Clause" if "Neither the name" in t or "neither the name" in t else "BSD-2-Clause"
    return "see license text"


# Vendored Go modules
vendor = os.path.join(SRC, "skvmd", "vendor")
with open(os.path.join(vendor, "modules.txt")) as f:
    for line in f:
        m = re.match(r"^# (\S+) (\S+)", line)
        if not m:
            continue
        mod, ver = m.groups()
        d = os.path.join(vendor, mod)
        texts, lic = [], "see license text"
        for name in sorted(os.listdir(d)) if os.path.isdir(d) else []:
            if re.match(r"(?i)^(licen[cs]e|copying|notice|patents)", name):
                p = os.path.join(d, name)
                texts.append(add_text(p, name))
                if re.match(r"(?i)^licen[cs]e", name):
                    with open(p, errors="replace") as lf:
                        lic = spdx_guess(lf.read())
        if not texts:
            sys.exit(f"collect-licenses: no license file for Go module {mod}")
        add(mod, ver, lic, "Go module (skvmd)", texts)

missing = [c["name"] for c in components if not c["texts"]]
with open(os.path.join(OUT, "index.json"), "w") as f:
    json.dump({"components": components}, f, indent=1)
print(f"licenses: {len(components)} components, "
      f"{len(os.listdir(os.path.join(OUT, 'texts')))} distinct texts"
      + (f"; no text shipped for: {', '.join(missing)}" if missing else ""))
