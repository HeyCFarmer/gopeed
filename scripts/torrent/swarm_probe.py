#!/usr/bin/env python3
"""swarm_probe.py - find every peer that still has a torrent, across trackers.

Why this exists
---------------
A BitTorrent swarm is discovered through the trackers listed inside the
.torrent file. That list is frozen at the time the torrent was created and
it is almost never updated. A tracker however keeps a *global* hash table:
if any peer announced a given info hash to it, it still knows about that
peer, even if the torrent itself was never registered there.

So for an old or badly seeded release, the announce list in the .torrent is
usually a subset of what is actually reachable. Asking many trackers about
the same info hash directly finds the rest of the swarm - and it is exactly
what a client does when it announces to every tracker it knows.

The same tool also reports how healthy each tracker is, so the dead ones can
be removed from the list that is injected into magnet links.

This only talks to the open tracker announce endpoints. No account, no
cookie, no session.

Usage
-----
  # Probe the swarm of a local .torrent file
  ./swarm_probe.py file.torrent

  # Probe the swarm of a magnet link
  ./swarm_probe.py "magnet:?xt=urn:btih:..."

  # Use an explicit tracker list instead of the built-in one
  ./swarm_probe.py file.torrent --trackers trackers.txt

  # Only check which trackers are alive
  ./swarm_probe.py file.torrent --health-only

  # Emit the healthy trackers in the format Gopeed's "custom trackers" field
  # expects
  ./swarm_probe.py file.torrent --health-only --format gopeed
"""

from __future__ import annotations

import argparse
import base64
import binascii
import collections
import concurrent.futures
import os
import re
import socket
import struct
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

USER_AGENT = "swarm_probe/1.0"
DEFAULT_TIMEOUT = 8.0


# ---------------------------------------------------------------------------
# Bencode
# ---------------------------------------------------------------------------


def bdecode(data: bytes):
    """Decode a bencoded value. Returns (value, rest)."""
    if not data:
        raise ValueError("empty bencoded data")
    char = data[:1]
    if char == b"i":
        end = data.index(b"e")
        return int(data[1:end]), data[end + 1:]
    if char == b"l":
        result = []
        data = data[1:]
        while data[:1] != b"e":
            value, data = bdecode(data)
            result.append(value)
        return result, data[1:]
    if char == b"d":
        result = {}
        data = data[1:]
        while data[:1] != b"e":
            key, data = bdecode(data)
            value, data = bdecode(data)
            result[key] = value
        return result, data[1:]
    if char.isdigit():
        colon = data.index(b":")
        length = int(data[:colon])
        start = colon + 1
        return data[start:start + length], data[start + length:]
    raise ValueError("bad bencode marker %r" % char)


def bdecode_with_len(data: bytes):
    """Decode a bencoded value. Returns (value, number of bytes consumed)."""
    value, rest = bdecode(data)
    return value, len(data) - len(rest)


def bdecode_all(data: bytes):
    value, _ = bdecode(data)
    return value


# ---------------------------------------------------------------------------
# Torrent and magnet parsing
# ---------------------------------------------------------------------------


def parse_torrent_file(path: str):
    with open(path, "rb") as handle:
        raw = handle.read()
    meta = bdecode_all(raw)
    info = meta.get(b"info", {})
    trackers = []
    announce = meta.get(b"announce")
    if isinstance(announce, bytes):
        trackers.append(announce.decode("utf-8", "replace"))
    for tier in meta.get(b"announce-list", []) or []:
        for entry in tier if isinstance(tier, list) else [tier]:
            if isinstance(entry, bytes):
                trackers.append(entry.decode("utf-8", "replace"))
    name = info.get(b"name", b"").decode("utf-8", "replace")
    length = info.get(b"length")
    if length is None and b"files" in info:
        length = sum(f.get(b"length", 0) for f in info[b"files"])
    return {
        "info_hash": info_hash_of(raw),
        "name": name,
        "length": length or 0,
        "trackers": trackers,
        "private": bool(info.get(b"private")),
        "piece_count": len(info.get(b"pieces", b"")) // 20,
    }


def info_hash_of(raw: bytes) -> bytes:
    """SHA-1 over the exact bytes of the info dictionary.

    The info dictionary is located by its "4:info" key and then decoded with
    an offset aware decoder, so the hashed bytes are the original ones rather
    than a re-encoding.
    """
    import hashlib

    marker = b"4:info"
    index = raw.find(marker)
    if index < 0:
        raise ValueError("no info dictionary in the torrent file")
    start = index + len(marker)
    _, consumed = bdecode_with_len(raw[start:])
    return hashlib.sha1(raw[start:start + consumed]).digest()


def bencode(value) -> bytes:
    if isinstance(value, int):
        return b"i%de" % value
    if isinstance(value, bytes):
        return b"%d:%s" % (len(value), value)
    if isinstance(value, str):
        return bencode(value.encode("utf-8"))
    if isinstance(value, list):
        return b"l" + b"".join(bencode(v) for v in value) + b"e"
    if isinstance(value, dict):
        items = sorted(
            ((k if isinstance(k, bytes) else k.encode("utf-8"), v)
             for k, v in value.items()),
            key=lambda kv: kv[0],
        )
        return b"d" + b"".join(bencode(k) + bencode(v) for k, v in items) + b"e"
    raise TypeError("cannot bencode %r" % type(value))


def parse_magnet(uri: str):
    parsed = urllib.parse.urlparse(uri)
    if parsed.scheme != "magnet":
        raise ValueError("not a magnet link")
    query = urllib.parse.parse_qs(parsed.query)
    info_hash = None
    for value in query.get("xt", []):
        if value.startswith("urn:btih:"):
            raw = value[len("urn:btih:"):]
            if len(raw) == 40:
                info_hash = binascii.unhexlify(raw)
            elif len(raw) == 32:
                import base64 as _b64
                info_hash = _b64.b64decode(urllib.parse.unquote(raw))
            break
    if info_hash is None:
        raise ValueError("no btih in the magnet link")
    trackers = []
    for value in query.get("tr", []):
        trackers.append(value)
    return {
        "info_hash": info_hash,
        "name": (query.get("dn", [""])[0]),
        "length": 0,
        "trackers": trackers,
        "private": False,
        "piece_count": 0,
    }


# ---------------------------------------------------------------------------
# Tracker announce
# ---------------------------------------------------------------------------


def announce_url(tracker: str, info_hash: bytes, port: int = 6881,
                 peer_id: bytes = b"-SW0001-" + b"0" * 12) -> str:
    params = {
        "info_hash": info_hash,
        "peer_id": peer_id,
        "port": str(port),
        "uploaded": "0",
        "downloaded": "0",
        "left": "0",
        "compact": "1",
        "numwant": "200",
        "event": "started",
    }
    separator = "&" if "?" in tracker else "?"
    return tracker + separator + urllib.parse.urlencode(params)


def parse_peers(payload: bytes):
    """Return the list of (ip, port) tuples from a bencoded announce reply."""
    reply = bdecode_all(payload)
    peers = reply.get(b"peers")
    result = []
    if isinstance(peers, bytes):
        for offset in range(0, len(peers) - 5, 6):
            chunk = peers[offset:offset + 6]
            ip = socket.inet_ntoa(chunk[:4])
            port = struct.unpack(">H", chunk[4:6])[0]
            result.append((ip, port))
    elif isinstance(peers, list):
        for entry in peers:
            if isinstance(entry, dict):
                ip = entry.get(b"ip", b"").decode("utf-8", "replace")
                port = entry.get(b"port", 0)
                if ip:
                    result.append((ip, port))
    return result


def query_tracker(tracker: str, info_hash: bytes, timeout: float):
    """Announce to one tracker. Returns a result dict."""
    started = time.time()
    result = {
        "tracker": tracker,
        "ok": False,
        "complete": 0,
        "incomplete": 0,
        "peers": [],
        "elapsed": 0.0,
        "error": None,
    }
    url = announce_url(tracker, info_hash)
    request = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            payload = response.read(1 << 20)
        reply = bdecode_all(payload)
        result["complete"] = int(reply.get(b"complete", 0) or 0)
        result["incomplete"] = int(reply.get(b"incomplete", 0) or 0)
        result["peers"] = parse_peers(payload)
        result["ok"] = True
        result["failure_reason"] = reply.get(b"failure reason", b"").decode("utf-8", "replace")
    except urllib.error.HTTPError as error:
        result["error"] = "HTTP %s" % error.code
        try:
            body = error.read(4096)
            reply = bdecode_all(body)
            result["failure_reason"] = reply.get(b"failure reason", b"").decode("utf-8", "replace")
        except Exception:
            pass
    except Exception as error:  # noqa: BLE001 - report every failure mode
        result["error"] = "%s: %s" % (type(error).__name__, error)
    result["elapsed"] = time.time() - started
    return result


# ---------------------------------------------------------------------------
# Tracker list
# ---------------------------------------------------------------------------

# A small, widely mirrored set of open trackers used as a bootstrap. The
# interesting part is that they are queried directly with the info hash, so
# they contribute peers even for torrents they never announced.
BOOTSTRAP_TRACKERS = [
    "udp://tracker.opentrackr.org:1337/announce",
    "udp://open.demonii.com:1337/announce",
    "udp://open.stealth.si:80/announce",
    "udp://tracker.torrent.eu.org:451/announce",
    "udp://exodus.desync.com:6969/announce",
    "udp://tracker.empire-js.us:1337/announce",
    "udp://tracker.openbittorrent.com:6969/announce",
    "udp://explodie.org:6969/announce",
    "udp://tracker.leechers-paradise.org:6969/announce",
    "udp://tracker.internetwarriors.net:1337/announce",
    "udp://open.demonii.com:1337/announce",
    "udp://tracker.dler.org:6969/announce",
    "udp://tracker.narayanarasimha.info:1337/announce",
    "udp://exodus.desync.com:6969/announce",
    "udp://tracker.openbittorrent.com:6969/announce",
    "http://tracker.opentrackr.org:1337/announce",
    "https://tracker.gbitt.info/announce",
    "https://tracker.btorrent.xyz/announce",
    "https://tracker.bt4gprx.com/announce",
    "https://tracker.nyaa.tracker.club/announce",
    "https://tracker.kao.pt/announce",
    "https://tracker.springtodream.org:1337/announce",
]


def load_tracker_file(path: str):
    trackers = []
    with open(path, "r", encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if not line or line.startswith("#"):
                continue
            trackers.append(line)
    return trackers


def fetch_public_lists(timeout: float = 15.0):
    """Download the two public tracker lists that Gopeed subscribes to."""
    urls = [
        "https://raw.githubusercontent.com/ngosang/trackerslist/master/trackers_all.txt",
        "https://raw.githubusercontent.com/XIU2/TrackersListCollection/master/all.txt",
    ]
    found = []
    for url in urls:
        try:
            request = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
            with urllib.request.urlopen(request, timeout=timeout) as response:
                body = response.read(4 << 20).decode("utf-8", "replace")
        except Exception as error:  # noqa: BLE001
            print("warning: could not fetch %s (%s)" % (url, error), file=sys.stderr)
            continue
        for line in body.splitlines():
            line = line.strip()
            if line and not line.startswith("#"):
                found.append(line)
    return found


def gopeed_tracker_lists(storage_hint: str = ""):
    """Read the tracker lists Gopeed already downloaded, if they are around."""
    urls = [
        "https://raw.githubusercontent.com/ngosang/trackerslist/master/trackers_all.txt",
        "https://raw.githubusercontent.com/XIU2/TrackersListCollection/master/all.txt",
    ]
    found = []
    for url in urls:
        name = url.rsplit("/", 1)[-1]
        for base in (storage_hint, os.path.expanduser("~/.local/share/gopeed")):
            candidate = os.path.join(base, name)
            if os.path.isfile(candidate):
                found.extend(load_tracker_file(candidate))
                break
    return found


# ---------------------------------------------------------------------------
# Reporting
# ---------------------------------------------------------------------------


def human_bytes(value: int) -> str:
    step = 1024.0
    amount = float(value)
    for unit in ("B", "KiB", "MiB", "GiB", "TiB"):
        if amount < step:
            return "%.1f %s" % (amount, unit)
        amount /= step
    return "%.1f PiB" % amount


def report(info, results, args):
    peers = collections.OrderedDict()
    for result in results:
        for peer in result["peers"]:
            peers.setdefault(peer, set()).add(result["tracker"])

    alive = [r for r in results if r["ok"]]
    dead = [r for r in results if not r["ok"]]
    complete = max((r["complete"] for r in alive), default=0)
    incomplete = max((r["incomplete"] for r in alive), default=0)

    print("=" * 72)
    print("torrent     : %s" % (info["name"] or "(unknown)"))
    if info["length"]:
        print("size        : %s" % human_bytes(info["length"]))
    print("info hash   : %s" % info["info_hash"].hex())
    print("trackers    : %d in the announce list, %d probed" %
          (len(info["trackers"]), len(results)))
    print("-" * 72)
    print("alive       : %d tracker(s)" % len(alive))
    print("best swarm  : %d seeder(s), %d leecher(s)" % (complete, incomplete))
    print("peers found : %d unique address(es)" % len(peers))
    print("=" * 72)

    if not args.health_only:
        print()
        print("tracker results")
        print("-" * 72)
        for result in sorted(results, key=lambda r: (-r["complete"], r["elapsed"])):
            if result["ok"]:
                print("  %-52s %5d seed %5d leech  %5.0f ms" % (
                    result["tracker"][:52], result["complete"],
                    result["incomplete"], result["elapsed"] * 1000))
            else:
                print("  %-52s FAIL %-28s" % (
                    result["tracker"][:52], (result["error"] or "")[:28]))
        print()

    if peers:
        print("peers (address -> number of trackers that know it)")
        print("-" * 72)
        for peer, trackers in sorted(peers.items(), key=lambda kv: -len(kv[1])):
            print("  %s:%-6d  seen by %d tracker(s)" % (peer[0], peer[1], len(trackers)))
        print()

    if args.format == "gopeed":
        print()
        print("paste into Gopeed -> Settings -> BT -> custom trackers:")
        print("-" * 72)
        for result in alive:
            print(result["tracker"])
    return alive, dead


# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------


def main():
    parser = argparse.ArgumentParser(
        description="Probe the real swarm of a torrent across many trackers.")
    parser.add_argument("target", help="a .torrent file or a magnet link")
    parser.add_argument("--trackers", help="file with one tracker URL per line")
    parser.add_argument("--extra", action="append", default=[],
                        help="additional tracker URL, repeatable")
    parser.add_argument("--health-only", action="store_true",
                        help="only report which trackers answer")
    parser.add_argument("--format", choices=["text", "gopeed"], default="text",
                        help="output format for the healthy tracker list")
    parser.add_argument("--timeout", type=float, default=DEFAULT_TIMEOUT)
    parser.add_argument("--workers", type=int, default=16)
    parser.add_argument("--no-bootstrap", action="store_true",
                        help="do not add the built-in tracker list")
    parser.add_argument("--fetch-lists", action="store_true",
                        help="also download the two public tracker lists that "
                             "Gopeed subscribes to (about 250 trackers)")
    parser.add_argument("--gopeed-lists", metavar="DIR", default="",
                        help="read the tracker lists Gopeed downloaded from DIR")
    args = parser.parse_args()

    target = args.target
    if target.startswith("magnet:"):
        info = parse_magnet(target)
    else:
        info = parse_torrent_file(target)

    trackers = []
    if args.trackers:
        trackers.extend(load_tracker_file(args.trackers))
    trackers.extend(args.extra)
    if not args.no_bootstrap:
        trackers.extend(BOOTSTRAP_TRACKERS)
    if args.fetch_lists:
        print("downloading the public tracker lists ...", file=sys.stderr)
        trackers.extend(fetch_public_lists())
    if args.gopeed_lists:
        trackers.extend(gopeed_tracker_lists(args.gopeed_lists))

    # The announce list of the torrent comes first, then the extra probes.
    ordered = list(dict.fromkeys(list(info["trackers"]) + trackers))
    if not ordered:
        print("no trackers to probe. Give a tracker list with --trackers, add "
              "--fetch-lists, or use a .torrent file that carries an announce "
              "list.", file=sys.stderr)
        return 2

    print("probing %d trackers for %s ..." % (len(ordered), info["info_hash"].hex())[:72])
    results = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as pool:
        futures = {
            pool.submit(query_tracker, tracker, info["info_hash"], args.timeout): tracker
            for tracker in ordered
        }
        for future in concurrent.futures.as_completed(futures):
            results.append(future.result())

    alive, dead = report(info, results, args)
    if not alive:
        print("no tracker answered. The swarm has to be found another way "
              "(a .torrent file from an indexer, or a different release).")
    return 0


if __name__ == "__main__":
    sys.exit(main())
