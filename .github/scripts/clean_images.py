"""Deletes old development images from ghcr.io, so that every merge to main doesn't leave one behind.

    GH_TOKEN=... python3 clean_images.py OWNER PACKAGE [--delete]

Without --delete it only prints what it would do. It keeps:
  - every image with a tag that doesn't start with "sha-": the releases, latest and edge
  - the newest KEEP_SHA images with a "sha-" tag
  - the untagged parts (one per platform, and their attestations) of those images
  - every untagged version younger than MIN_AGE: a release that is being built right now has
    pushed its parts, but not yet the tag that refers to them

If one of the kept images can't be read, it stops before it deletes anything.
"""

import base64
import json
import os
import sys
import urllib.error
import urllib.request
from datetime import datetime, timedelta, timezone

KEEP_SHA = 5
MIN_AGE = timedelta(days=1)
INDEX_TYPES = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json"


def tags(version):
    return version["metadata"]["container"]["tags"]


def split_tagged(versions):
    """The tagged versions to keep, and the "sha-" ones that are too old."""
    dev, keep = [], []
    for v in versions:
        if tags(v):
            (dev if all(t.startswith("sha-") for t in tags(v)) else keep).append(v)
    newest = sorted(
        (v for v in dev + keep if any(t.startswith("sha-") for t in tags(v))),
        key=lambda v: v["created_at"],
        reverse=True,
    )[:KEEP_SHA]
    keep += [v for v in dev if v in newest]
    return keep, [v for v in dev if v not in newest]


def unused_parts(versions, needed, now):
    """The untagged versions that no kept image refers to and that no running build can still need."""
    return [
        v
        for v in versions
        if not tags(v) and v["name"] not in needed and now - datetime.fromisoformat(v["updated_at"]) > MIN_AGE
    ]


def request(url, method="GET", **headers):
    with urllib.request.urlopen(urllib.request.Request(url, method=method, headers=headers), timeout=30) as r:
        body = r.read()
        return json.loads(body) if body else None


def main():
    args = [a for a in sys.argv[1:] if a != "--delete"]
    if len(args) != 2:
        sys.exit(__doc__)
    owner, package = args
    token = os.environ["GH_TOKEN"]
    api = f"https://api.github.com/users/{owner}/packages/container/{package}/versions"
    api_headers = {"Authorization": f"Bearer {token}", "Accept": "application/vnd.github+json"}

    versions = []
    while batch := request(f"{api}?per_page=100&page={len(versions) // 100 + 1}", **api_headers):
        versions += batch
        if len(batch) < 100:
            break

    keep, old = split_tagged(versions)
    if not keep:
        sys.exit("No image to keep was found, so nothing is deleted.")

    login = base64.b64encode(f"{owner}:{token}".encode()).decode()
    scope = f"repository:{owner}/{package}:pull"
    pull = request(f"https://ghcr.io/token?service=ghcr.io&scope={scope}", Authorization=f"Basic {login}")["token"]
    needed = set()
    for v in keep:
        url = f"https://ghcr.io/v2/{owner}/{package}/manifests/{v['name']}"
        index = request(url, Authorization=f"Bearer {pull}", Accept=INDEX_TYPES)
        needed |= {part["digest"] for part in index["manifests"]}
    missing = needed - {v["name"] for v in versions}
    if missing:
        sys.exit(f"Parts of kept images aren't in the list of versions, so nothing is deleted: {sorted(missing)}")

    # The images go before their parts: if this stops halfway, no image is left with a part missing.
    old += unused_parts(versions, needed, datetime.now(timezone.utc))
    print(f"{len(versions)} versions, {len(old)} to delete")
    for v in sorted(keep, key=lambda v: v["created_at"], reverse=True):
        print("keep  ", v["created_at"], ", ".join(tags(v)))
    for v in old:
        print("delete", v["created_at"], ", ".join(tags(v)) or f"untagged {v['name'][:19]}")
        if "--delete" in sys.argv:
            try:
                request(f"{api}/{v['id']}", method="DELETE", **api_headers)
            except urllib.error.HTTPError as e:
                if e.code != 404:  # 404: already gone
                    sys.exit(f"Deleting version {v['id']} failed: {e.code} {e.read().decode(errors='replace')[:300]}")


if __name__ == "__main__":
    main()
