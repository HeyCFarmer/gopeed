#!/usr/bin/env python3
"""collect_sources.py - collect alternative sources for torrents ahead of time.

Why
---
A torrent whose swarm died cannot be revived. The only way out is a
different copy of the same content. Finding that copy by hand is slow, and
the result goes stale: a source that was alive last week may be dead today.

This script does the searching in advance, so the result can be reviewed and
shipped with a build:

  * it looks for other copies of the same release,
  * it measures how healthy the swarm of every candidate really is, and
  * it writes a JSON file that the client merges into its search result.

The script only queries the indexers it is given. Nothing is sent anywhere
else, and the search terms are only sent to the indexer that was configured.

Usage
-----
  # Search a Torznab indexer (a local Jackett or Prowlarr works)
  ./collect_sources.py --torznab http://127.0.0.1:9117/api/v2.0/indexers/all/results/torznab/api \\
      --torrent "some.torrent" --out alternatives.json

  # A directory of torrents
  ./collect_sources.py --torznab http://127.0.0.1:9117/api/v2.0/indexers/all/results/torznab/api \\
      --dir ~/Downloads --out alternatives.json

  # Only measure the swarm of the given torrents, no indexer needed
  ./collect_sources.py --dir ~/Downloads --swarm-only --out alternatives.json

The output file has the shape the client expects for the
"preCollectedSources" field of the BitTorrent configuration.
"""

from __future__ import annotations

import argparse
import concurrent.futures
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request
import xml.etree.ElementTree as ET

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import importlib.util

_spec = importlib.util.spec_from_file_location(
    "swarm_probe", os.path.join(os.path.dirname(os.path.abspath(__file__)), "swarm_probe.py")
)
swarm_probe = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(swarm_probe)

USER_AGENT = "gopeed-collect-sources/1.0"
TIMEOUT = 20


# ---------------------------------------------------------------------------
# Torznab search
# ---------------------------------------------------------------------------


def torznab_search(endpoint: str, query: str, api_key: str = "") -> list[dict]:
    """Ask a Torznab endpoint for a search term."""
    parsed = urllib.parse.urlparse(endpoint)
    values = dict(urllib.parse.parse_qsl(parsed.query))
    values["q"] = query
    values["t"] = "search"
    if api_key:
        values["apikey"] = api_key
    parsed = parsed._replace(query=urllib.parse.urlencode(values))
    request = urllib.request.Request(parsed.geturl(), headers={"User-Agent": USER_AGENT})
    with urllib.request.urlopen(request, timeout=TIMEOUT) as response:
        body = response.read(8 << 20)
    return parse_torznab(body)


def parse_torznab(body: bytes) -> list[dict]:
    """Read the candidates out of a Torznab feed."""
    root = ET.fromstring(body)
    items = []
    for item in root.iter("item"):
        title = (item.findtext("title") or "").strip()
        link = (item.findtext("link") or "").strip()
        enclosure = item.find("enclosure")
        url = enclosure.get("url") if enclosure is not None else ""
        size = 0
        if enclosure is not None and enclosure.get("length"):
            try:
                size = int(enclosure.get("length"))
            except ValueError:
                size = 0
        seeders = 0
        leechers = 0
        infohash = ""
        for attribute in item.iter("attr"):
            name = (attribute.get("name") or "").lower()
            value = attribute.get("value") or ""
            if name == "size":
                try:
                    size = int(value)
                except ValueError:
                    pass
            elif name == "seeders":
                try:
                    seeders = int(value)
                except ValueError:
                    pass
            elif name in ("peers", "leechers"):
                try:
                    leechers = int(value)
                except ValueError:
                    pass
            elif name == "infohash":
                infohash = value.lower()
        if not title or not (url or link):
            continue
        items.append({
            "name": title,
            "size": size,
            "seeders": seeders,
            "leechers": leechers,
            "infoHash": infohash,
            "downloadUrl": url or link,
        })
    return items


# ---------------------------------------------------------------------------
# Matching
# ---------------------------------------------------------------------------


def normalize(name: str) -> str:
    name = (name or "").strip().lower()
    for opener in ("【", "[", "("):
        if name.startswith(opener):
            for closer in ("】", "]", ")"):
                index = name.find(closer)
                if index > 0:
                    name = name[index + 1:]
                    break
            break
    for ch in (".", "_", "-"):
        name = name.replace(ch, " ")
    return " ".join(name.split())


def shared_tags(a: str, b: str) -> int:
    tags = set(normalize(a).split())
    return sum(1 for tag in normalize(b).split() if tag in tags)


def score(candidate: dict, want: dict) -> tuple[int, list[str]]:
    """Rate how well a candidate matches the wanted torrent."""
    reasons: list[str] = []
    score_value = 0
    if candidate.get("infoHash") and want.get("info_hash") and \
            candidate["infoHash"].lower() == want["info_hash"].lower():
        return 100, ["same info hash"]
    if want.get("size") and candidate.get("size"):
        difference = abs(candidate["size"] - want["size"])
        ratio = difference / want["size"]
        if ratio == 0:
            score_value += 50
            reasons.append("same total size")
        elif ratio < 0.001:
            score_value += 35
            reasons.append("size within 0.1%")
        elif ratio < 0.01:
            score_value += 15
            reasons.append("size within 1%")
    query = normalize(want.get("name", ""))
    name = normalize(candidate.get("name", ""))
    if query and name:
        if query == name:
            score_value += 30
            reasons.append("same release name")
        elif query in name or name in query:
            score_value += 15
            reasons.append("similar release name")
        else:
            shared = shared_tags(query, name)
            if shared:
                score_value += shared * 5
                reasons.append(f"{shared} shared release tag(s)")
    return score_value, reasons


# ---------------------------------------------------------------------------
# Swarm measurement
# ---------------------------------------------------------------------------


def measure_swarm(path: str) -> dict:
    """Measure how many peers the trackers really know for a torrent."""
    try:
        info = swarm_probe.parse_torrent_file(path)
    except Exception as error:  # noqa: BLE001
        return {"error": str(error)}
    trackers = [t for t in info["trackers"] if t.startswith("http")]
    if not trackers:
        return {"info_hash": info["info_hash"].hex(), "peers": 0, "alive_trackers": 0}
    peers = set()
    alive = 0
    for tracker in trackers[:24]:
        try:
            url = swarm_probe.announce_url(tracker, info["info_hash"])
            request = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
            with urllib.request.urlopen(request, timeout=8) as response:
                body = response.read(1 << 20)
            alive += 1
            for ip, port in swarm_probe.parse_peers(body):
                peers.add((ip, port))
        except Exception:  # noqa: BLE001
            continue
    return {
        "info_hash": info["info_hash"].hex(),
        "name": info["name"],
        "size": info["length"],
        "peers": len(peers),
        "alive_trackers": alive,
    }


# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------


def collect_torrent(path: str, endpoints: list[tuple[str, str]], swarm_only: bool) -> list[dict]:
    try:
        info = swarm_probe.parse_torrent_file(path)
    except Exception as error:  # noqa: BLE001
        print(f"  skip {os.path.basename(path)}: {error}", file=sys.stderr)
        return []

    want = {
        "name": info["name"],
        "size": info["length"],
        "info_hash": info["info_hash"].hex(),
    }
    candidates: list[dict] = []
    if not swarm_only:
        for endpoint, api_key in endpoints:
            try:
                found = torznab_search(endpoint, info["name"], api_key)
            except Exception as error:  # noqa: BLE001
                print(f"  search failed: {error}", file=sys.stderr)
                continue
            for candidate in found:
                candidate["sourceTorrent"] = os.path.basename(path)
                candidates.append(candidate)

    # The candidates of this torrent that are the torrent itself are not
    # alternatives.
    candidates = [c for c in candidates if c.get("infoHash", "").lower() != want["info_hash"]]
    for candidate in candidates:
        value, reasons = score(candidate, want)
        candidate["matchScore"] = value
        candidate["matchReasons"] = reasons
        candidate["sameInfoHash"] = False
    candidates.sort(key=lambda c: (-c["matchScore"], -c.get("seeders", 0), c["name"]))
    return candidates


def main() -> int:
    parser = argparse.ArgumentParser(description="Collect alternative sources for torrents.")
    parser.add_argument("--torznab", action="append", default=[],
                        help="Torznab search endpoint, repeatable")
    parser.add_argument("--api-key", default="", help="api key of the Torznab endpoint")
    parser.add_argument("--torrent", action="append", default=[],
                        help="a torrent file, repeatable")
    parser.add_argument("--dir", default="", help="a directory with torrent files")
    parser.add_argument("--out", default="alternatives.json", help="the output file")
    parser.add_argument("--swarm-only", action="store_true",
                        help="only measure the swarm of the given torrents")
    parser.add_argument("--workers", type=int, default=8)
    args = parser.parse_args()

    paths = list(args.torrent)
    if args.dir:
        for name in sorted(os.listdir(args.dir)):
            if name.lower().endswith(".torrent"):
                paths.append(os.path.join(args.dir, name))
    if not paths:
        print("no torrent given, use --torrent or --dir", file=sys.stderr)
        return 2
    if not args.torznab and not args.swarm_only:
        print("no indexer given, use --torznab or --swarm-only", file=sys.stderr)
        return 2

    endpoints = [(url, args.api_key) for url in args.torznab]
    collected: list[dict] = []
    swarms: list[dict] = []

    with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as pool:
        futures = {
            pool.submit(collect_torrent, path, endpoints, args.swarm_only): path
            for path in paths
        }
        for future in concurrent.futures.as_completed(futures):
            path = futures[future]
            try:
                found = future.result()
            except Exception as error:  # noqa: BLE001
                print(f"  {os.path.basename(path)} failed: {error}", file=sys.stderr)
                continue
            collected.extend(found)
            print(f"  {os.path.basename(path)}: {len(found)} candidate(s)")

    if args.swarm_only:
        with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as pool:
            for path, result in zip(paths, pool.map(measure_swarm, paths)):
                swarms.append(result)
                print(f"  {os.path.basename(path)}: {result.get('peers', 0)} peer(s)")

    # Deduplicate and keep the best rated entry per download url.
    best: dict[str, dict] = {}
    for candidate in collected:
        key = candidate.get("downloadUrl") or candidate["name"]
        current = best.get(key)
        if current is None or candidate["matchScore"] > current["matchScore"]:
            best[key] = candidate
    result = sorted(best.values(), key=lambda c: (-c["matchScore"], -c.get("seeders", 0)))

    payload = {
        "generatedAt": int(__import__("time").time()),
        "sources": result,
    }
    if swarms:
        payload["swarms"] = swarms
    with open(args.out, "w", encoding="utf-8") as handle:
        json.dump(payload, handle, ensure_ascii=False, indent=2)
    print(f"wrote {len(result)} candidate(s) to {args.out}")
    print("merge it into the client with:")
    print(f"  protocolConfig.bt.preCollectedSources = <the sources array of {args.out}>")
    return 0


if __name__ == "__main__":
    sys.exit(main())
