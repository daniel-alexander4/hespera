#!/usr/bin/env python3
"""Regenerate internal/opencourses' catalogs from the sources' own pages.

    python3 -I internal/opencourses/gen/catalog.py internal/opencourses

Writes catalog_yale.go, catalog_cs50.go and catalog_stanford.go. It reads:

  - Open Yale Courses: each course's page on oyc.yale.edu for its lecture
    titles, and the Internet Archive's file list for the item that holds its
    videos (name, size, SHA-1 of the h.264 MP4 the add downloads).
  - CS50: each course's page and week pages on cs50.harvard.edu for the
    lecture titles and the 720p MP4 and English .srt on cdn.cs50.net, and a
    HEAD of each MP4 for its size.
  - Stanford Engineering Everywhere: each course's page and lecture pages on
    see.stanford.edu, and a HEAD of each MP4 for its size.

Nothing is downloaded but pages, file lists and HEAD answers. A course whose
lectures can't all be resolved is left out with a warning, never written half.
Stdlib only.
"""
import html as H
import json
import os
import re
import sys
import urllib.error
import urllib.parse
import urllib.request

UA = {"User-Agent": "Hespera catalog generator (+https://github.com/daniel-alexander4/hespera)"}


def fetch(url):
    with urllib.request.urlopen(urllib.request.Request(url, headers=UA), timeout=60) as r:
        return r.read().decode("utf-8", "replace")


def head_size(url):
    req = urllib.request.Request(url, headers=UA, method="HEAD")
    with urllib.request.urlopen(req, timeout=60) as r:
        if r.status != 200:
            raise RuntimeError(f"{url}: HTTP {r.status}")
        if urllib.parse.urlsplit(r.geturl()).netloc != urllib.parse.urlsplit(url).netloc:
            raise RuntimeError(f"{url}: redirected off its host to {r.geturl()}")
        n = int(r.headers.get("Content-Length") or 0)
        if n <= 0:
            raise RuntimeError(f"{url}: no length")
        return n


def text(s):
    return " ".join(H.unescape(re.sub(r"<[^>]+>", " ", s)).split())


def gostr(s):
    return json.dumps(s, ensure_ascii=False)


def warn(msg):
    print("WARN:", msg, file=sys.stderr)


# ---------------------------------------------------------------- Open Yale

YALE = [
    # (key, oyc path, archive item, title, lecturer)
    ("phil-176", "philosophy/phil-176", "OpenYaleCoursePhilosophyOfDeath", "Yale PHIL 176: Death", "Shelly Kagan"),
    ("econ-252-08", "economics/econ-252-08", "OpenYaleCourseFinancialMarketsWithProfessorRobertShiller",
     "Yale ECON 252: Financial Markets (2008)", "Robert Shiller"),
    ("plsc-114", "political-science/plsc-114", "OpenYaleCourseIntroductionToPoliticalPhilosophy",
     "Yale PLSC 114: Introduction to Political Philosophy", "Steven B. Smith"),
    ("hist-116", "history/hist-116", "OpenYaleCourse-Hist116TheAmericanRevolution",
     "Yale HIST 116: The American Revolution", "Joanne Freeman"),
    ("hist-202", "history/hist-202", "OpenYaleCourseEuropeanCivilization1648-1945WithProfesso",
     "Yale HIST 202: European Civilization, 1648-1945", "John Merriman"),
]


def yale_titles(path):
    page = fetch(f"https://oyc.yale.edu/{path}")
    out = {}
    for n, t in re.findall(r'href="/[^"]*?/lecture-(\d+)"[^>]*>(.*?)</a>', page, re.S):
        t = text(t)
        if t and int(n) not in out:
            out[int(n)] = t
    return out


def yale_number(name):
    m = re.search(r"_(\d+)_\d+\.", name) or re.match(r"(\d+)[.-]", name)
    return int(m.group(1)) if m else None


def yale_course(key, path, item, title, lecturer):
    titles = yale_titles(path)
    meta = json.loads(fetch(f"https://archive.org/metadata/{item}"))
    files = meta.get("files") or []
    if not files:
        raise RuntimeError(f"{item}: the archive lists no files")
    # The video the add downloads: an original MP4 when the uploader gave one,
    # else the archive's own h.264 MP4 made from the original.
    orig = [f for f in files if f.get("source") == "original" and f["name"].lower().endswith(".mp4")]
    vids = orig or [f for f in files if f.get("source") == "derivative" and f.get("format") == "h.264"]
    lectures = []
    for f in vids:
        n = yale_number(f["name"])
        if n is None or n not in titles:
            raise RuntimeError(f"{item}: {f['name']} has no lecture number on oyc.yale.edu")
        if not f.get("sha1") or not int(f.get("size") or 0):
            raise RuntimeError(f"{item}: {f['name']} has no size or SHA-1")
        lectures.append({"n": n, "title": titles[n], "file": f["name"], "size": int(f["size"]), "sha1": f["sha1"]})
    lectures.sort(key=lambda l: l["n"])
    if len({l["n"] for l in lectures}) != len(lectures):
        raise RuntimeError(f"{item}: two files claim one lecture")
    if len(lectures) < len(titles):
        warn(f"{item}: {len(lectures)} of {len(titles)} lectures are on the archive")
    return {"key": key, "title": title, "lecturer": lecturer, "page": f"https://oyc.yale.edu/{path}",
            "archive": item, "lectures": lectures}


# ---------------------------------------------------------------- CS50

CS50 = [
    # (key, title when the site's own isn't the course's name)
    ("x", "CS50's Introduction to Computer Science"),
    ("python", None), ("ai", None), ("web", None), ("sql", None), ("cybersecurity", None),
    ("r", None), ("games", None), ("scratch", None), ("technology", None), ("business", None), ("law", None),
]


def cs50_course(key, title):
    base = f"https://cs50.harvard.edu/{key}/"
    page = fetch(base)
    if not title:
        m = re.search(r"<title>([^<]+)", page)
        title = H.unescape(m.group(1)).strip()
    weeks = []
    for w in re.findall(r'href="(weeks/[a-z0-9]+/)"', page):
        if w not in weeks:
            weeks.append(w)
    image = ""
    m = re.search(r'<meta property="og:image" content="(https://cs50\.harvard\.edu/[^"]+)"', page)
    if m:
        image = m.group(1)
    lectures = []
    for i, w in enumerate(weeks):
        wp = fetch(base + w)
        h1 = [text(x) for x in re.findall(r"<h1[^>]*>(.*?)</h1>", wp, re.S)]
        name = h1[-1] if h1 else w
        m = re.match(r"Week (\d+)\s*(.*)$", name)
        if m:
            name = f"Week {m.group(1)}" + (f": {m.group(2)}" if m.group(2) else "")
        mp4 = [u for u in dict.fromkeys(re.findall(r'https://cdn\.cs50\.net/[^"\' ]+?-720p\.mp4', wp))
               if "/lang/" not in u and "/es/" not in u and "/pt/" not in u and "-hdr" not in u]
        if len(mp4) != 1:
            raise RuntimeError(f"{base}{w}: {len(mp4)} 720p lecture files")
        stem = mp4[0].rsplit("/", 1)[1][: -len("-720p.mp4")]
        srt = [u for u in dict.fromkeys(re.findall(r'https://cdn\.cs50\.net/[^"\' ]+?/lang/en/[^"\' /]+\.srt', wp))
               if u.endswith(f"/{stem}.srt")]
        lectures.append({"n": i + 1, "title": name, "url": mp4[0], "srt": srt[0] if srt else "",
                         "size": head_size(mp4[0])})
    if not lectures:
        raise RuntimeError(f"{base}: no lectures")
    return {"key": key, "title": title, "lecturer": "David J. Malan", "page": base, "image": image,
            "lectures": lectures}


# ---------------------------------------------------------------- Stanford

# (code, lecturer): the instructor each course page names (read 2026-12-07).
STANFORD = [
    ("CS106A", "Mehran Sahami"),
    ("CS106B", "Julie Zelenski"),
    ("CS107", "Jerry Cain"),
    ("CS223A", "Oussama Khatib"),
    ("CS229", "Andrew Ng"),
    ("EE261", "Brad Osgood"),
    ("EE263", "Stephen Boyd"),
    ("EE364A", "Stephen Boyd"),
    ("EE364B", "Stephen Boyd"),
]


def stanford_course(code, lecturer):
    base = f"https://see.stanford.edu/Course/{code}"
    page = fetch(base)
    heads = [text(x) for x in re.findall(r"<h[1-4][^>]*>(.*?)</h[1-4]>", page, re.S)]
    name = next(h for h in heads if h.startswith(code + " - "))
    title = f"Stanford {code}: " + name[len(code) + 3:]
    ids = []
    for i in re.findall(rf'href="/Course/{code}/(\d+)"', page):
        if i not in ids:
            ids.append(i)
    lectures = []
    for i, lid in enumerate(ids):
        lp = fetch(f"{base}/{lid}")
        lh = [text(x) for x in re.findall(r"<h[1-4][^>]*>(.*?)</h[1-4]>", lp, re.S)]
        lt = next((h for h in lh if re.match(r"Lecture \d+", h)), f"Lecture {i + 1}")
        m = re.match(r"Lecture (\d+)\s*-\s*(.+)$", lt)
        lt = m.group(2) if m else lt
        vids = list(dict.fromkeys(re.findall(r'href="(/videos/[^"]+\.mp4)"', lp)))
        want = f"/videos/courses/see/{code}/{code}-lecture{i + 1:02d}.mp4"
        if want not in vids:
            raise RuntimeError(f"{base}/{lid}: no {want}")
        url = "https://see.stanford.edu" + want
        lectures.append({"n": i + 1, "title": lt, "url": url, "srt": "", "size": head_size(url)})
    return {"key": code, "title": title, "lecturer": lecturer, "page": base, "lectures": lectures}


# ---------------------------------------------------------------- output

HEADER = """// Code generated by internal/opencourses/gen/catalog.py from {src}; DO NOT EDIT.
// Regenerate with: python3 -I internal/opencourses/gen/catalog.py internal/opencourses

package opencourses

"""


def emit(path, var, src, courses):
    out = [HEADER.format(src=src), f"var {var} = []Course{{\n"]
    for c in courses:
        out.append("\t{\n")
        out.append(f"\t\tKey: {gostr(c['key'])}, Title: {gostr(c['title'])},\n")
        if c.get("lecturer"):
            out.append(f"\t\tLecturer: {gostr(c['lecturer'])},\n")
        out.append(f"\t\tPage: {gostr(c['page'])},\n")
        if c.get("archive"):
            out.append(f"\t\tArchiveID: {gostr(c['archive'])},\n")
        if c.get("image"):
            out.append(f"\t\tImage: {gostr(c['image'])},\n")
        out.append("\t\tLectures: []Lecture{\n")
        for l in c["lectures"]:
            parts = [f"N: {l['n']}", f"Title: {gostr(l['title'])}"]
            if l.get("file"):
                parts += [f"File: {gostr(l['file'])}", f"SHA1: {gostr(l['sha1'])}"]
            if l.get("url"):
                parts.append(f"URL: {gostr(l['url'])}")
            if l.get("srt"):
                parts.append(f"Captions: {gostr(l['srt'])}")
            parts.append(f"Size: {l['size']}")
            out.append("\t\t\t{" + ", ".join(parts) + "},\n")
        out.append("\t\t},\n\t},\n")
    out.append("}\n")
    with open(path, "w") as fh:
        fh.write("".join(out))
    print(f"{path}: {len(courses)} courses, {sum(len(c['lectures']) for c in courses)} lectures, "
          f"{sum(l['size'] for c in courses for l in c['lectures']) / 1e9:.1f} GB")


def build(specs, fn):
    out = []
    for s in specs:
        try:
            out.append(fn(*s) if isinstance(s, tuple) else fn(s))
        except (RuntimeError, urllib.error.URLError, StopIteration, ValueError) as e:
            warn(f"left out {s if isinstance(s, str) else s[0]}: {e!r}")
    return out


def main():
    outdir = sys.argv[1]
    emit(os.path.join(outdir, "catalog_yale.go"), "yaleCourses", "oyc.yale.edu and archive.org",
         build(YALE, yale_course))
    emit(os.path.join(outdir, "catalog_cs50.go"), "cs50Courses", "cs50.harvard.edu and cdn.cs50.net",
         build(CS50, cs50_course))
    emit(os.path.join(outdir, "catalog_stanford.go"), "stanfordCourses", "see.stanford.edu",
         build(STANFORD, stanford_course))


if __name__ == "__main__":
    main()
