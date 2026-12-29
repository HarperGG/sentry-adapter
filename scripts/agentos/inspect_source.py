"""AgentOS: sync a fixed branch, then search one pinned bare-repo tree."""
import re
import stat
import subprocess
import sys
import time
from pathlib import Path

from dulwich.objects import Blob, Commit, Tree
from dulwich.repo import Repo

PULL = Path(__file__).with_name("pull_branch.py")
WORD = re.compile(r"[a-zA-Z0-9_\u4e00-\u9fff.-]{1,64}")
PRIVATE = re.compile(r"password|secret|authorization|cookie|token|private.key|https?://|[a-z0-9+/]{40}", re.I)
SOURCE = (".ts", ".tsx", ".vue", ".js", ".jsx")
SKIP = {"node_modules", "dist", "vendor", "assets", "__tests__", "tests", "mock"}
# Search for both the visible symptom and the operations that feed it.
IMAGE = ("图片加载", "图像加载", "加载图片", "加载图像", "图片请求", "图片地址")
SIGNING = ("presign", "pre_sign", "getsign", "签名", "signedurl")
GROUPS = (("图片加载", "图像加载", "加载图片", "加载图像", "图片异常"),
          SIGNING, ("onerror", "加载失败"), (".src =", ".src=", "getimageurl", "getimgurl"))
IMAGE_CONTEXT = re.compile(r"image|img|camera|图片|图像|底图|相机|\.src\s*=", re.I)
UPLOAD_CONTEXT = re.compile(r"upload|putobject|上传", re.I)


def parse(args):
    branch, module, *terms = args
    if branch not in ("master", "develop") or not WORD.fullmatch(module):
        raise ValueError
    release = None
    if terms and re.fullmatch(r"sha=[0-9a-f]{40}", terms[-1]):
        release = terms.pop()[4:].encode()
    if not 1 <= len(terms) <= 4 or not all(WORD.fullmatch(t) for t in terms):
        raise ValueError
    return branch, module.lower(), [t.lower() for t in terms], release


def sync(branch):
    import fcntl  # AgentOS Linux workspace, shared between sessions
    with PULL.open("rb") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        result = subprocess.run([sys.executable, str(PULL), "--branch", branch],
                                capture_output=True, timeout=13, check=True)
        m = re.search(rb"^" + branch.encode() + rb"\s+\S+ -> ([0-9a-f]{40})\b",
                      result.stdout, re.M)
        if not m:
            raise ValueError
        head = m[1]
        with Repo("./annotation_fro") as repo:
            if repo.refs[b"refs/heads/" + branch.encode()] != head:
                raise ValueError
            root(repo, head)
        return head


def root(repo, sha):
    commit = repo[sha]
    if not isinstance(commit, Commit) or not isinstance(repo[commit.tree], Tree):
        raise ValueError
    return repo[commit.tree]


def files(repo, tree, path=""):
    for name, mode, oid in tree.iteritems():
        name = name.decode("utf-8", "replace")
        if name.startswith(".") or name in SKIP:
            continue
        if stat.S_ISDIR(mode):
            yield from files(repo, repo[oid], path + name + "/")
        elif stat.S_ISREG(mode) and name.endswith(SOURCE) and not name.endswith((".min.js", ".d.ts")):
            yield path + name, oid


def search(repo, sha, module, terms, deadline):
    _, src = root(repo, sha)[b"src"]
    tree = repo[src]
    if module != "any":
        for part in ("views", "label", module):
            child = next((oid for name, mode, oid in tree.iteritems()
                          if stat.S_ISDIR(mode) and name.decode("utf-8", "replace").lower() == part), None)
            if child is None:
                return [], "unknown_module"
            tree = repo[child]
    targets = list(files(repo, tree))
    targets.sort(key=lambda p: (not any(t in p[0].lower() for t in terms), len(p[0])))
    image_query = any(key in term for key in IMAGE for term in terms)
    groups = [(t,) for t in terms if not image_query or t not in GROUPS[0]]
    if image_query:
        groups.extend(GROUPS)
    hits = {}
    partial = False
    for path, oid in targets:
        if time.monotonic() > deadline:
            partial = True
            break
        blob = repo[oid]
        if not isinstance(blob, Blob) or blob.raw_length() > 1024 * 1024:
            continue
        source = blob.data.decode("utf-8", "replace")
        lower = source.lower()
        matches = [(n, group) for n, group in enumerate(groups) if any(k in lower for k in group)]
        if not matches:
            continue
        lines = source.splitlines()
        for priority, group in matches:
            for i, line in enumerate(lines):
                if len(line) > 360 or PRIVATE.search(line):
                    continue
                if not any(key in line.lower() for key in group):
                    continue
                # Avoid picking an upload signature or unrelated resource handler
                # over the caller that actually sets the image source.
                context = "\n".join(lines[max(0, i-5):i+6]) if image_query else ""
                if group == SIGNING and UPLOAD_CONTEXT.search(context):
                    continue
                score = (line.lstrip().startswith(("//", "*", "/*")), priority,
                         image_query and not IMAGE_CONTEXT.search(context),
                         not any(s in line.lower() for s in ("throw ", "error", "await ", "message", "失败")), i)
                key = (priority, path)
                if key not in hits or score < hits[key][0]:
                    hits[key] = (score, path, i, lines)
    chosen = []
    seen = set()
    # Prefer distinct query terms to repeated instances of the same message.
    ranked = sorted(hits.values(), key=lambda h: h[0])
    for repeat in (False, True):
        for score, path, i, lines in ranked:
            if (score[1] in seen) != repeat or any(p == path and abs(i-j) <= 8 for p, j, _ in chosen):
                continue
            context = []
            for j in range(max(0, i-5), min(len(lines), i+5)):
                s = lines[j].strip()
                if s and not PRIVATE.search(s):
                    context.append(f"{j+1} {s[:112]}")
            chosen.append((path, i, "\n".join(context)))
            seen.add(score[1])
            if len(chosen) >= 4:
                return chosen, "partial" if partial else "ok"
    return chosen, "partial" if partial else "ok"


def main(args):
    branch, module, terms, release = parse(args)
    head = sync(branch)
    with Repo("./annotation_fro") as repo:
        sha = release if release and release in repo else head
        hits, status = search(repo, sha, module, terms, time.monotonic() + 4)
    print(f"SYNC_OK {branch} {head.decode()} READ {sha.decode()} SEARCH {status} HITS {len(hits)}")
    for path, line, context in hits:
        print(f"annotation_fro@{sha[:10].decode()}:{Path(path).name}:{line+1}\n{context}")


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except Exception as err:
        # Never expose subprocess output, environment or credentials on failure.
        sys.exit("SOURCE_UNAVAILABLE " + type(err).__name__)

