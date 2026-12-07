#!/usr/bin/env python3
"""Regenerate internal/opencourses' list of Open Yale's audio-only courses.

    python3 -I internal/opencourses/gen/yale_audio.py internal/opencourses

Writes catalog_yale_audio.go: every audio item in the Internet Archive's
openyalecourses collection (Audiobooks -> Free audiobooks -> Open Yale
lectures), each with its lectures in number order (the uploader's MP3, its
size and SHA-1) and its item tile (the cover). It reads the archive's search
and each item's file list, and downloads no audio.

The items were uploaded by an individual, not Yale, so every file is pinned by
size and SHA-1 and the add refuses a download that doesn't match. A course
whose lectures can't all be pinned is left out with a warning, never written
half. Stdlib only.
"""
import json
import os
import re
import sys
import urllib.error
import urllib.parse
import urllib.request

UA = {"User-Agent": "Hespera catalog generator (+https://github.com/daniel-alexander4/hespera)"}
PREFIX = "Open Yale Courses: "

# LECTURERS names each course's professor, keyed by archive item, for when
# the item gives no creator (none of the 42 does, Dec 2026). From Open
# Yale's own course list (oyc.yale.edu/courses), matched by course title;
# Listening to Music and The Moral Foundations of Politics are no longer in
# that list, and come from the same page's note that Craig Wright's and
# Ian Shapiro's courses were moved to Coursera.
LECTURERS = {
    "oyc_African_American_History": "Jonathan Holloway",
    "oyc_Capitalism_Success__Crisis_and_Reform": "Douglas W. Rae",
    "oyc_Cervantes_Don_Quixote": "Roberto González Echevarría",
    "oyc_Dante_in_Translation": "Giuseppe Mazzotta",
    "oyc_Death": "Shelly Kagan",
    "oyc_Early_Modern_England": "Keith E. Wrightson",
    "oyc_Environmental_Politics_and_Law": "John Wargo",
    "oyc_Epidemics_in_Western_Society_Since_1600": "Frank Snowden",
    "oyc_European_Civilization__1648-1945": "John Merriman",
    "oyc_Financial_Markets_2008": "Robert J. Shiller",
    "oyc_Financial_Markets_2011": "Robert J. Shiller",
    "oyc_Financial_Theory": "John Geanakoplos",
    "oyc_Foundations_of_Modern_Social_Theory": "Iván Szelényi",
    "oyc_France_Since_1871": "John Merriman",
    "oyc_Freshman_Organic_Chemistry_I": "J. Michael McBride",
    "oyc_Freshman_Organic_Chemistry_II": "J. Michael McBride",
    "oyc_Frontiers_and_Controversies_in_Astrophysics": "Charles Bailyn",
    "oyc_Frontiers_of_Biomedical_Engineering": "W. Mark Saltzman",
    "oyc_Fundamentals_of_Physics_I": "Ramamurti Shankar",
    "oyc_Fundamentals_of_Physics_II": "Ramamurti Shankar",
    "oyc_Game_Theory": "Ben Polak",
    "oyc_Global_Problems_of_Population_Growth": "Robert Wyman",
    "oyc_Hemingway__Fitzgerald__Faulkner": "Wai Chee Dimock",
    "oyc_Introduction_to_Ancient_Greek_History": "Donald Kagan",
    "oyc_Introduction_to_Political_Philosophy": "Steven B. Smith",
    "oyc_Introduction_to_Psychology": "Paul Bloom",
    "oyc_Introduction_to_the_New_Testament_History_and_Literature": "Dale B. Martin",
    "oyc_Introduction_to_the_Old_Testament_Hebrew_Bible": "Christine Hayes",
    "oyc_Introduction_to_Theory_of_Literature": "Paul H. Fry",
    "oyc_Listening_to_Music": "Craig Wright",
    "oyc_Milton": "John Rogers",
    "oyc_Modern_Poetry": "Langdon Hammer",
    "oyc_Philosophy_and_the_Science_of_Human_Nature": "Tamar Gendler",
    "oyc_Principles_of_Evolution__Ecology_and_Behavior": "Stephen C. Stearns",
    "oyc_Roman_Architecture": "Diana E. E. Kleiner",
    "oyc_The_American_Novel_Since_1945": "Amy Hungerford",
    "oyc_The_American_Revolution": "Joanne Freeman",
    "oyc_The_Atmosphere__the_Ocean__and_Environmental_Change": "Ronald B. Smith",
    "oyc_The_Civil_War_and_Reconstruction_Era": "David W. Blight",
    "oyc_The_Early_Middle_Ages": "Paul Freedman",
    "oyc_The_Moral_Foundations_of_Politics": "Ian Shapiro",
    "oyc_The_Psychology__Biology_and_Politics_of_Food": "Kelly D. Brownell",
}


def fetch_json(url):
    with urllib.request.urlopen(urllib.request.Request(url, headers=UA), timeout=60) as r:
        return json.loads(r.read().decode("utf-8", "replace"))


def gostr(s):
    return json.dumps(s, ensure_ascii=False)


def warn(msg):
    print("WARN:", msg, file=sys.stderr)


def first(v):
    if isinstance(v, list):
        return v[0] if v else ""
    return v or ""


def items():
    q = urllib.parse.urlencode({"q": "collection:(openyalecourses) AND mediatype:(audio)", "fl[]": "identifier",
                                "rows": "500", "output": "json"})
    docs = fetch_json("https://archive.org/advancedsearch.php?" + q)["response"]["docs"]
    return sorted(d["identifier"] for d in docs)


def course(item):
    meta = fetch_json(f"https://archive.org/metadata/{urllib.parse.quote(item)}")
    md = meta.get("metadata") or {}
    if md.get("mediatype") != "audio":
        raise RuntimeError(f"{item}: not an audio item")
    title = first(md.get("title")).strip()
    if title.startswith(PREFIX):
        title = title[len(PREFIX):].strip()
    if not title:
        raise RuntimeError(f"{item}: no title")
    files = meta.get("files") or []
    lectures = []
    for f in files:
        name = f.get("name", "")
        if f.get("source") != "original" or not name.lower().endswith(".mp3"):
            continue
        # The number leads the name ("17 - Options Markets.mp3"); one file of
        # Financial Markets (2011) is named for Yale's recording instead
        # (econ252_16_032811.mp3) and carries it only in its track tag.
        m = re.match(r"(\d+)\s*-\s*(.+)\.mp3$", name, re.I)
        tm = re.match(r"\s*(\d+)", str(first(f.get("track"))))
        if not m and not tm:
            raise RuntimeError(f"{item}: {name} has no lecture number")
        n = int(m.group(1)) if m else int(tm.group(1))
        if not f.get("sha1") or not int(f.get("size") or 0):
            raise RuntimeError(f"{item}: {name} has no size or SHA-1")
        # The file's own title tag keeps the ? and : its name had to lose.
        lt = str(first(f.get("title")) or (m.group(2) if m else "") or f"Lecture {n}")
        lt = re.sub(r"\s*,(\s*,)+", ",", " ".join(lt.split()))
        lectures.append({"n": n, "title": lt, "file": name, "size": int(f["size"]),
                         "sha1": f["sha1"].lower(), "length": float(f.get("length") or 0)})
    if not lectures:
        raise RuntimeError(f"{item}: no MP3 lectures")
    lectures.sort(key=lambda l: l["n"])
    if len({l["n"] for l in lectures}) != len(lectures):
        raise RuntimeError(f"{item}: two files claim one lecture")
    tile = [f for f in files if f.get("format") == "Item Tile" and f["name"].lower().endswith(".jpg")]
    cover = None
    if tile and tile[0].get("sha1") and int(tile[0].get("size") or 0):
        cover = {"name": tile[0]["name"], "size": int(tile[0]["size"]), "sha1": tile[0]["sha1"].lower()}
    else:
        warn(f"{item}: no item tile; the course is added without a cover")
    lecturer = first(md.get("creator")).strip() or LECTURERS.get(item, "")
    return {"id": item, "title": title, "lecturer": lecturer, "cover": cover,
            "seconds": int(round(sum(l["length"] for l in lectures))), "lectures": lectures}


HEADER = """// Code generated by internal/opencourses/gen/yale_audio.py from archive.org; DO NOT EDIT.
// Regenerate with: python3 -I internal/opencourses/gen/yale_audio.py internal/opencourses

package opencourses

"""


def emit(path, courses):
    out = [HEADER, "var yaleAudioCourses = []AudioCourse{\n"]
    for c in courses:
        out.append("\t{\n")
        out.append(f"\t\tID: {gostr(c['id'])}, Title: {gostr(c['title'])},\n")
        if c["lecturer"]:
            out.append(f"\t\tLecturer: {gostr(c['lecturer'])},\n")
        if c["cover"]:
            cv = c["cover"]
            out.append(f"\t\tCover: CoverFile{{Name: {gostr(cv['name'])}, SHA1: {gostr(cv['sha1'])}, Size: {cv['size']}}},\n")
        out.append(f"\t\tSeconds: {c['seconds']},\n")
        out.append("\t\tLectures: []Lecture{\n")
        for l in c["lectures"]:
            out.append(f"\t\t\t{{N: {l['n']}, Title: {gostr(l['title'])}, File: {gostr(l['file'])}, "
                       f"SHA1: {gostr(l['sha1'])}, Size: {l['size']}}},\n")
        out.append("\t\t},\n\t},\n")
    out.append("}\n")
    with open(path, "w") as fh:
        fh.write("".join(out))
    print(f"{path}: {len(courses)} courses, {sum(len(c['lectures']) for c in courses)} lectures, "
          f"{sum(l['size'] for c in courses for l in c['lectures']) / 1e9:.1f} GB")


def main():
    out = []
    for item in items():
        try:
            out.append(course(item))
        except (RuntimeError, urllib.error.URLError, ValueError, KeyError) as e:
            warn(f"left out {item}: {e!r}")
    out.sort(key=lambda c: c["title"].lower())
    emit(os.path.join(sys.argv[1], "catalog_yale_audio.go"), out)


if __name__ == "__main__":
    main()
