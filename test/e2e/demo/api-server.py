#!/usr/bin/env python3
"""api-server.py — local stub GitHub API for the #869 demo GIF.

The e2e harness (test/e2e/run.sh, lib.sh) points GITHUB_API at a local
HTTP stub during its legs; the demo does the same, so every curl the
token wrapper makes is a real HTTP round-trip with deterministic,
canned answers. The server serves:

  GET  /app/installations?per_page=100
  POST /app/installations/<id>/access_tokens
  GET  /repos/<owner>/<name>
  GET  /repos/<owner>/<name>/labels            (?per_page=)
  POST /repos/<owner>/<name>/labels
  DELETE /repos/<owner>/<name>/labels/<name>
  GET  /repos/<owner>/<name>/contents/<path>   (?ref= — bare-origin git)
  GET  /ping                                   {"sandbox": <root>}
  GET  /app                                    (JWT — pinned App identity)
  GET  /app/installations/<id>/repositories    (JWT — exactly the demo repo)
  GET  /settings/apps/new                      (pairing form stand-in)
  POST /settings/apps/new                      (manifest consent → 302 code)
  POST /app-manifests/<code>/conversions       (single-use code → App pair)

State lives in files inside the demo sandbox (gh-state/labels.tsv);
repository contents come from the sandbox's bare origin at the
requested ref, so a real `git push` to that origin is what flips a
contents 404 to a 200 (the #908 tape pushes only its empty baseline —
nothing re-pushes the scaffolds, so those GETs stay 404 on the tape).
Pairing state (issued and burned conversion codes) lives only in
process memory.
The server self-exits after DEMO_API_LIFETIME seconds so a render
leaves nothing running behind it.
"""

import base64
import html
import json
import os
import subprocess
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, quote, unquote

SANDBOX = sys.argv[1]
ORIGIN = sys.argv[2]
REPO = "mlhamel/factory-e2e"
OWNER = REPO.split("/")[0]
LIFETIME = float(os.environ.get("DEMO_API_LIFETIME", "600"))
LABELS = os.path.join(SANDBOX, "gh-state", "labels.tsv")
DEMO_TOKEN = "ghs_demo7710DEMOINSTALLATIONTOKEN0notacredential"
EXPIRES = "2027-01-01T00:00:00Z"
REPO_ID = 770
APP_ID = 771
APP_SLUG = "mlhamel-factory-agent"          # appDeriveName("mlhamel/factory-e2e")
APP_URL = "https://github.com/apps/" + APP_SLUG
APP_NODE_ID = "APP_demo771"
PEM_PATH = os.path.join(SANDBOX, "demo-app-key.pem")
APP_CODES = []                              # issued single-use pairing codes
BURNED_CODES = set()                        # codes already swapped for the pair

os.makedirs(os.path.join(SANDBOX, "gh-state"), exist_ok=True)


def deadline():
    threading.Timer(LIFETIME, lambda: os._exit(0)).start()


def read_labels():
    out = []
    try:
        with open(LABELS, encoding="utf-8") as f:
            for line in f:
                line = line.rstrip("\n")
                if line:
                    parts = line.split("\t")
                    out.append({
                        "id": len(out) + 1,
                        "name": parts[0],
                        "default": False,
                    })
                    if len(parts) > 1:
                        out[-1]["color"] = parts[1].lstrip("#")
                    if len(parts) > 2:
                        out[-1]["description"] = parts[2]
    except FileNotFoundError:
        pass
    return out


def write_labels(rows):
    tmp = LABELS + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        for row in rows:
            f.write("\t".join([row["name"],
                               row.get("color", ""),
                               row.get("description", "")]) + "\n")
    os.replace(tmp, LABELS)


def token_ok(auth):
    prefixes = ("token ", "Bearer ", "bearer ")
    return any(auth == p + DEMO_TOKEN for p in prefixes)


def jwt_ok(auth):
    """RS256 App-JWT check: shape, iss, freshness, openssl signature."""
    parts = auth[7:].split(".") if auth.startswith("Bearer ") else []
    b64 = lambda seg: base64.urlsafe_b64decode(seg + "=" * (-len(seg) % 4))
    try:
        header, payload, sig = (b64(p) for p in parts)
        header = json.loads(header)
        payload = json.loads(payload)
    except Exception:
        return False
    if header.get("alg") != "RS256":
        return False
    if payload.get("iss") != str(APP_ID):
        return False  # bogus App id -> 401: exactly the neg leg's wall
    if int(payload.get("exp", 0)) < time.time():
        return False
    pem = os.path.join(SANDBOX, "demo-app.pub.pem")
    if not os.path.exists(pem):
        return True  # identity + freshness already enforced
    try:
        sigfile = os.path.join(SANDBOX, "gh-state", ".jwt-sig")
        with open(sigfile, "wb") as f:
            f.write(sig)
        check = subprocess.run(
            ["openssl", "dgst", "-sha256", "-verify", pem,
             "-signature", sigfile],
            input=(parts[0] + "." + parts[1]).encode(),
            capture_output=True, check=False)
    except OSError:
        return False
    return check.returncode == 0


# --- GitHub App manifest flow (#1011) -----------------------------------------
# Stand-in for the github side of `factory setup` pairing. The real
# binary's conversions POST targets the hardwired setupAPIBase, so the
# demo walks the flow through a surrogate consumer: the shell case
# replays factory's exact HTTP moves against this stub (GET the form,
# POST the manifest, swap the code). POSTing the manifest is consent
# in stand-in terms — a pinned 302 lands code + the echoed state on
# the manifest's redirect_url, the shape github.com hands factory after
# a confirmed consent — and conversions swap that single-use code for
# the recorded App pair: id 771 plus the LIVE demo key file, so the
# converted credentials are literally the pair the demo mints with.
# Issued codes count up from a pin ("democode-1", …) so every pairing
# run has the same shape on every render.

def settings_new_page(state):
    """GET /settings/apps/new — appRootPage's github.com twin."""
    action = "/settings/apps/new"
    if state:
        action += "?state=" + quote(state, safe='')
    return (
        "<html><head><title>factory demo — App registration form</title></head>"
        "<body><h1>Create the demo GitHub App</h1>"
        f"<p>Local stand-in for github.com/settings/apps/new; the App is "
        f"installed on {REPO} only (select repositories).</p>"
        '<form method="post" action="' + action + '">'
        '<textarea name="manifest" rows="8" cols="60"></textarea>'
        '<button type="submit">Create the App</button></form></body></html>'
    )


def consent_page(manifest, redirect):
    """The interstitial github.com shows before redirecting with the code."""
    name = html.escape(str(manifest.get("name") or ""))
    events = ", ".join(html.escape(str(e)) for e in
                       (manifest.get("default_events") or [])) or "none"
    perms = ", ".join(html.escape(str(p)) for p in
                      (manifest.get("default_permissions") or [])) or "none"
    target = html.escape(redirect, quote=True)
    return (
        "<html><head><title>factory demo — consent</title></head><body>"
        f"<h1>Authorize {name}</h1>"
        f"<p>Consent granted by the stand-in for the installation on "
        f"{REPO} (events: {events}; permissions: {perms}). The code in the "
        f"redirect is single-use, exactly like github.com's.</p>"
        f'<p><a href="{target}">Continue</a></p></body></html>'
    )


class Handler(BaseHTTPRequestHandler):
    """One guard per endpoint class, like the real API:

    /app/* routes (the App credential dance) demand a valid App JWT —
    b64url RS256 JSON (header/payload/signature) whose iss equals the
    demo App id, whose exp is still live, and whose signature opens
    under openssl with the sandbox demo-app.pub.pem. Everything else demands the
    freshly minted installation token. A bogus --app-id therefore dies
    on the very same wall real GitHub puts up (401), which is what the
    neg-app-id leg proves.
    """
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):  # keep the demo terminal clean
        pass

    def send(self, code, obj):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def send_html(self, code, body, extra=()):
        data = body.encode()
        self.send_response(code)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(data)))
        for key, value in extra:
            self.send_header(key, value)
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        path, _, query = self.path.partition("?")
        ref = "main"
        for kv in query.split("&"):
            if kv.startswith("ref="):
                ref = kv[4:]

        if path == "/ping":
            self.send(200, {"sandbox": SANDBOX, "repo": REPO, "lifetime": LIFETIME})
            return
        if path == "/settings/apps/new":
            state = parse_qs(query, keep_blank_values=True).get("state", [""])[0]
            self.send_html(200, settings_new_page(state))
            return
        if path == "/app" or path.startswith("/app/"):
            if not jwt_ok(self.headers.get("Authorization", "")):
                self.send(401, {"message": "Bad credentials"})
                return
        if path == "/app":
            self.send(200, {"id": APP_ID, "slug": APP_SLUG,
                            "node_id": APP_NODE_ID, "html_url": APP_URL,
                            "created_at": "2026-01-01T00:00:00Z"})
            return
        if path == f"/app/installations/{APP_ID}/repositories":
            self.send(200, {"total_count": 1,
                            "repository_selection": "selected",
                            "repositories": [{"id": REPO_ID,
                                              "node_id": "R_demo770",
                                              "full_name": REPO,
                                              "private": False}]})
            return
        if path == "/app/installations":
            self.send(200, [{"id": APP_ID, "app_id": APP_ID,
                             "account": {"login": OWNER}}])
            return
        if path.startswith("/repos/"):
            if not token_ok(self.headers.get("Authorization", "")):
                self.send(401, {"message": "Bad credentials"})
                return
        if path == f"/repos/{REPO}":
            self.send(200, {"id": 770, "full_name": REPO,
                            "name": REPO.split("/")[1],
                            "nameWithOwner": REPO,
                            "default_branch": "main"})
            return
        if path == f"/repos/{REPO}/labels":
            self.send(200, read_labels())
            return
        if path.startswith(f"/repos/{REPO}/contents/"):
            rel = path[len(f"/repos/{REPO}/contents/"):]
            try:
                subprocess.run(
                    ["git", "-C", ORIGIN, "cat-file", "-e",
                     f"{ref}:{rel}", "--"],
                    check=True, capture_output=True)
                self.send(200, {"type": "file", "path": rel,
                                "name": rel.rsplit("/", 1)[-1],
                                "ref": ref, "encoding": "none",
                                "content": ""})
            except subprocess.CalledProcessError:
                self.send(404, {"message": "Not Found"})
            return
        self.send(404, {"message": "Not Found"})

    def pair_app(self, query):
        """POST /settings/apps/new — consent stand-in, pinned 302."""
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length) if length else b""
        form = parse_qs(body.decode("utf-8", "replace"), keep_blank_values=True)
        raw = (form.get("manifest") or [""])[0]
        try:
            manifest = json.loads(raw)
        except ValueError:
            self.send(400, {"message": "the manifest form field is not a JSON manifest"})
            return
        if not isinstance(manifest, dict) or not manifest.get("name"):
            self.send(400, {"message": "the manifest carries no App name"})
            return
        redirect = manifest.get("redirect_url")
        if not isinstance(redirect, str) or \
                not redirect.startswith(("http://", "https://")):
            self.send(400, {"message": "the manifest carries no http(s) redirect_url"})
            return
        state = (form.get("state") or [""])[0]
        for kv in query.split("&"):
            if kv.startswith("state="):
                state = unquote(kv[len("state="):])
        code = "democode-%d" % (len(APP_CODES) + 1)
        APP_CODES.append(code)
        location = redirect + ("&" if "?" in redirect else "?")
        location += "code=" + quote(code, safe='')
        if state:
            location += "&state=" + quote(state, safe='')
        self.send_html(302, consent_page(manifest, redirect),
                       extra=[("Location", location)])

    def convert_manifest(self, path):
        """POST /app-manifests/<code>/conversions — single-use swap."""
        prefix, suffix = "/app-manifests/", "/conversions"
        code = unquote(path[len(prefix):][:-len(suffix)])
        if code not in APP_CODES:
            self.send(404, {"message": "Not Found"})
            return
        if code in BURNED_CODES:
            self.send(410, {"message": "the registration code was already "
                                       "converted — each code is single-use"})
            return
        try:
            with open(PEM_PATH, encoding="utf-8") as f:
                pem = f.read()
        except OSError:
            self.send(500, {"message": f"the demo App key is missing: {PEM_PATH}"})
            return
        BURNED_CODES.add(code)
        self.send(201, {"id": APP_ID, "slug": APP_SLUG, "node_id": APP_NODE_ID,
                        "html_url": APP_URL, "pem": pem})

    def do_POST(self):
        path, _, query = self.path.partition("?")

        if path == "/settings/apps/new":
            self.pair_app(query)
            return
        if path.startswith("/app-manifests/") and path.endswith("/conversions"):
            self.convert_manifest(path)
            return

        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length) if length else b"{}"
        try:
            payload = json.loads(body.decode() or "{}")
        except (ValueError, UnicodeDecodeError):
            self.send(400, {"message": "Bad Request"})
            return

        if path == f"/app/installations/{APP_ID}/access_tokens":
            if not jwt_ok(self.headers.get("Authorization", "")):
                self.send(401, {"message": "Bad credentials"})
                return
            self.send(201, {"token": DEMO_TOKEN, "expires_at": EXPIRES})
            return
        if self.path.startswith("/repos/"):
            if not token_ok(self.headers.get("Authorization", "")):
                self.send(401, {"message": "Bad credentials"})
                return
        if self.path == f"/repos/{REPO}/labels":
            rows = read_labels()
            for row in rows:
                if row["name"] == payload.get("name"):
                    self.send(422, {"message": "name already exists on this repository"})
                    return
            rows.append({"name": payload.get("name", ""),
                         "color": payload.get("color", ""),
                         "description": payload.get("description", "")})
            write_labels(rows)
            self.send(201, {"id": len(rows), "default": False, **rows[-1]})
            return
        self.send(404, {"message": "Not Found"})

    def do_DELETE(self):
        path, _, _ = self.path.partition("?")
        if path.startswith("/repos/"):
            if not token_ok(self.headers.get("Authorization", "")):
                self.send(401, {"message": "Bad credentials"})
                return
        if path.startswith(f"/repos/{REPO}/labels/"):
            name = path[len(f"/repos/{REPO}/labels/"):]
            rows = [r for r in read_labels() if r["name"] != name]
            write_labels(rows)
            self.send(200, {"deleted": name})
            return
        self.send(404, {"message": "Not Found"})


if __name__ == "__main__":
    wanted = int(sys.argv[3])
    server = ThreadingHTTPServer(("127.0.0.1", wanted), Handler)
    port = server.server_address[1]
    pid = os.getpid()
    pidpath = os.environ.get("DEMO_API_PID", "/tmp/factory-demo-api.pid")
    portpath = os.environ.get("DEMO_API_PORT", "/tmp/factory-demo-api.port")
    with open(pidpath, "w", encoding="utf-8") as f:
        f.write(f"{pid}\n")
    if wanted == 0:  # ephemeral: env.sh learns the port from this file
        with open(portpath, "w", encoding="utf-8") as f:
            f.write(f"{port}\n")
    deadline()
    print(f"api pid {pid} port {port} sandbox {SANDBOX}", flush=True)
    server.serve_forever()
