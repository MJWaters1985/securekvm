#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Write the software bill of materials of a SecureKVM image (SPDX 2.3 JSON).

    scripts/sbom.py out/<board> > out/<board>/sbom.spdx.json

Every component comes from the image's license index (out/<board>/legal/
index.json, written by collect-licenses.py: SecureKVM, the kernel, each
Buildroot package, the Go standard library and each Go module). The
image files are listed with their SHA-256. The document's time is
SOURCE_DATE_EPOCH and its namespace is derived from the image's hashes,
so the same build gives the same document.
"""
import hashlib
import json
import os
import re
import sys
import time
import uuid

O = sys.argv[1] if len(sys.argv) == 2 else sys.exit(__doc__.strip().splitlines()[2].strip())
FILES = ["rootfs.squashfs", "boot-a.img", "boot-b.img"]
# A plain SPDX license expression (identifiers joined with AND/OR/WITH);
# anything else, e.g. a comma-separated list, is kept as a comment.
SPDX_EXPR = re.compile(r"^\(?[A-Za-z0-9.+-]+\)?( (AND|OR|WITH) \(?[A-Za-z0-9.+-]+\)?)*$")


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for b in iter(lambda: f.read(1 << 20), b""):
            h.update(b)
    return h.hexdigest()


def spdx_id(text):
    return "SPDXRef-" + re.sub(r"[^A-Za-z0-9.-]+", "-", text).strip("-")


def main():
    release = {}
    with open(os.path.join(O, "securekvm-release")) as f:
        for line in f:
            k, _, v = line.strip().partition("=")
            release[k] = v
    board, version = release["SECUREKVM_BOARD"], release["SECUREKVM_VERSION"]
    with open(os.path.join(O, "legal", "index.json")) as f:
        components = json.load(f)["components"]
    epoch = int(os.environ.get("SOURCE_DATE_EPOCH") or sys.exit("sbom: SOURCE_DATE_EPOCH not set"))

    files = [(name, sha256(os.path.join(O, name))) for name in FILES]
    ns = uuid.uuid5(uuid.NAMESPACE_URL, "securekvm:" + ",".join(h for _, h in files))

    image = "SPDXRef-image"
    packages = [{
        "SPDXID": image,
        "name": "SecureKVM image for %s" % board,
        "versionInfo": version,
        "downloadLocation": "NOASSERTION",
        "filesAnalyzed": False,
        "licenseConcluded": "NOASSERTION",
        "licenseDeclared": "NOASSERTION",
        "copyrightText": "NOASSERTION",
        "comment": "Root filesystem (with its dm-verity hash tree) and the boot images of both slots.",
    }]
    relationships = [{"spdxElementId": "SPDXRef-DOCUMENT", "relationshipType": "DESCRIBES",
                      "relatedSpdxElement": image}]
    seen = set()
    for c in components:
        sid = spdx_id("package-%s-%s" % (c["name"], c.get("version") or ""))
        if sid in seen:
            continue
        seen.add(sid)
        lic = (c.get("license") or "").strip()
        p = {
            "SPDXID": sid,
            "name": c["name"],
            "downloadLocation": "NOASSERTION",
            "filesAnalyzed": False,
            "licenseConcluded": "NOASSERTION",
            "licenseDeclared": lic if SPDX_EXPR.match(lic) else "NOASSERTION",
            "copyrightText": "NOASSERTION",
        }
        if c.get("version"):
            p["versionInfo"] = c["version"]
        notes = []
        if lic and not SPDX_EXPR.match(lic):
            notes.append("License as declared: " + lic)
        if c.get("source"):
            notes.append("Source: " + c["source"])
        if notes:
            p["comment"] = "; ".join(notes)
        packages.append(p)
        relationships.append({"spdxElementId": image, "relationshipType": "CONTAINS",
                              "relatedSpdxElement": sid})

    doc = {
        "spdxVersion": "SPDX-2.3",
        "dataLicense": "CC0-1.0",
        "SPDXID": "SPDXRef-DOCUMENT",
        "name": "securekvm-%s-%s" % (board, version),
        "documentNamespace": "urn:uuid:%s" % ns,
        "creationInfo": {
            "created": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(epoch)),
            "creators": ["Tool: securekvm-sbom.py"],
        },
        "packages": packages,
        "files": [{
            "SPDXID": spdx_id("file-" + name),
            "fileName": "./" + name,
            "checksums": [{"algorithm": "SHA256", "checksumValue": h}],
            "licenseConcluded": "NOASSERTION",
            "copyrightText": "NOASSERTION",
        } for name, h in files],
        "relationships": relationships + [
            {"spdxElementId": image, "relationshipType": "CONTAINS", "relatedSpdxElement": spdx_id("file-" + n)}
            for n, _ in files],
    }
    json.dump(doc, sys.stdout, indent=1, sort_keys=True)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
