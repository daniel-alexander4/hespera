#!/usr/bin/env python3
"""Regenerate ../places.bin.gz and ../exits.csv, the data places.go reads.

    python3 -I gen.py fetch DIR    # download the sources into DIR
    python3 -I gen.py build DIR    # write the two files from DIR

Hespera itself never contacts either site: this runs by hand before a release.

places.bin.gz: every Census "place" (cities, towns and named communities) in
the states below (a community sharing its name with another is left out), from the Census Bureau's 1:500,000 cartographic boundary
files (public domain). Gzipped; places one after another, each:
    name NUL, state (2 bytes), 1 when it is an incorporated city or town else 0,
    varint ring count, then per ring a varint point count and that many
    zigzag-varint (dx, dy) pairs in 1/SCALE degree, from (0, 0) per ring.

exits.csv: road, exit number, latitude, longitude, one line per freeway exit
in the same states, from OpenStreetMap (© OpenStreetMap contributors, ODbL
1.0). A derived database: it stays under the ODbL, see third_party/openstreetmap/NOTICE.

To add a state: its FIPS code below, then fetch and build.
"""
import collections
import gzip
import json
import pathlib
import re
import struct
import sys
import urllib.parse
import urllib.request
import zipfile

STATES = {"CA": "06", "OR": "41", "WA": "53"}
YEAR = "2024"
SCALE = 10000
INCORPORATED = {"25", "43", "47"}  # city, town, village; the rest are named communities
OVERPASS = "https://overpass-api.de/api/interpreter"
UA = {"User-Agent": "Hespera data generator"}


def fetch(d):
    d.mkdir(parents=True, exist_ok=True)
    for st, fips in STATES.items():
        name = f"cb_{YEAR}_{fips}_place_500k.zip"
        get(f"https://www2.census.gov/geo/tiger/GENZ{YEAR}/shp/{name}", None, d / f"place{fips}.zip")
        # Each exit is a point on a road; the road's own number is on the way.
        q = (f'[out:json][timeout:120];area["ISO3166-2"="US-{st}"][admin_level=4]->.a;'
             "node(area.a)[highway=motorway_junction][ref]->.j;.j out;"
             'way(bn.j)[highway~"^(motorway|trunk|primary)$"][ref];out;')
        get(OVERPASS, urllib.parse.urlencode({"data": q}).encode(), d / f"exits{st}.json")


def get(url, data, to):
    with urllib.request.urlopen(urllib.request.Request(url, data, UA), timeout=180) as r:
        to.write_bytes(r.read())
    print(to, to.stat().st_size)


def shapes(path):
    """(attributes, rings) of every polygon in a zipped shapefile."""
    z = zipfile.ZipFile(path)
    n = {x[-3:]: x for x in z.namelist()}
    b, d = z.read(n["shp"]), z.read(n["dbf"])
    rows, head, size = struct.unpack("<IHH", d[4:12])
    fields, o, p = [], 32, 1
    while d[o] != 13:
        fields.append((d[o:o + 11].split(b"\0")[0].decode(), p, d[o + 16]))
        p += d[o + 16]
        o += 32
    o, i = 100, 0
    while o < len(b):
        length = struct.unpack(">I", b[o + 4:o + 8])[0] * 2
        r = b[o + 8:o + 8 + length]
        o += 8 + length
        at = head + i * size
        i += 1
        if struct.unpack("<I", r[:4])[0] != 5:
            continue
        parts, points = struct.unpack("<2I", r[36:44])
        starts = list(struct.unpack(f"<{parts}I", r[44:44 + 4 * parts])) + [points]
        v = struct.unpack(f"<{2 * points}d", r[44 + 4 * parts:44 + 4 * parts + 16 * points])
        yield ({f: d[at + p:at + p + l].decode("utf8").strip() for f, p, l in fields},
               [[(v[2 * k], v[2 * k + 1]) for k in range(starts[j], starts[j + 1])] for j in range(parts)])
    assert i == rows, (path, i, rows)


def varint(n):
    out = bytearray()
    while n > 127:
        out.append(n & 127 | 128)
        n >>= 7
    out.append(n)
    return bytes(out)


def zigzag(n):
    return varint(n * 2 if n >= 0 else -n * 2 - 1)


def place_name(s):
    # "San Buenaventura (Ventura)", "El Paso de Robles (Paso Robles)": the
    # name people use is the one in brackets.
    m = re.fullmatch(r".+ \((.+)\)", s)
    return m[1] if m else s


def places(d):
    out, count = bytearray(), 0
    for st, fips in STATES.items():
        rows = sorted(shapes(d / f"place{fips}.zip"), key=lambda s: (s[0]["NAME"], s[0]["GEOID"]))
        # A folder is a name, so a name is one place: of two the city stays (a
        # Fairview by Tillamook would put its cameras in the one by Portland).
        names = collections.Counter(place_name(a["NAME"]) for a, _ in rows)
        for a, rings in rows:
            if names[place_name(a["NAME"])] > 1 and a["LSAD"] not in INCORPORATED:
                continue
            packed = []
            for ring in rings:
                pts = []
                for x, y in ring:
                    q = (round(x * SCALE), round(y * SCALE))
                    if not pts or pts[-1] != q:
                        pts.append(q)
                if len(pts) >= 4:
                    packed.append(pts)
            if not packed:
                continue
            count += 1
            out += place_name(a["NAME"]).encode() + b"\0" + st.encode()
            out += bytes([a["LSAD"] in INCORPORATED]) + varint(len(packed))
            for pts in packed:
                out += varint(len(pts))
                px = py = 0
                for x, y in pts:
                    out += zigzag(x - px) + zigzag(y - py)
                    px, py = x, y
    return gzip.compress(bytes(out), 9, mtime=0), count


def road_key(ref):
    """The road's number, with a letter that is part of it: "I 5" 5, "OR 99E" 99E.
    A business or historic route is another road: None."""
    m = re.fullmatch(r"\s*[A-Z]+ (\d+[A-Z]?)(?: Express)?\s*", ref)
    return m[1] if m else None


def exits(d):
    rows = set()
    for st in STATES:
        el = json.loads((d / f"exits{st}.json").read_text())["elements"]
        nodes = {e["id"]: e for e in el if e["type"] == "node"}
        for w in el:
            if w["type"] != "way":
                continue
            for road in filter(None, map(road_key, w["tags"]["ref"].split(";"))):
                for n in w["nodes"]:
                    m = n in nodes and re.match(r"\d+", nodes[n]["tags"].get("ref", ""))
                    # Letters go: 41A and 41B are both exit 41.
                    if m and int(m[0]) > 0:
                        rows.add((road, int(m[0]), round(nodes[n]["lat"], 4), round(nodes[n]["lon"], 4)))
    order = sorted(rows, key=lambda r: (int(re.match(r"\d+", r[0])[0]), r))
    return "".join(f"{r},{n},{la:.4f},{lo:.4f}\n" for r, n, la, lo in order), len(rows)


def build(d):
    to = pathlib.Path(__file__).resolve().parent.parent
    b, n = places(d)
    (to / "places.bin.gz").write_bytes(b)
    print("places", n, len(b), "bytes")
    s, n = exits(d)
    (to / "exits.csv").write_text(s)
    print("exits", n, len(s), "bytes")


if __name__ == "__main__":
    if len(sys.argv) != 3 or sys.argv[1] not in ("fetch", "build"):
        sys.exit(__doc__)
    {"fetch": fetch, "build": build}[sys.argv[1]](pathlib.Path(sys.argv[2]))
