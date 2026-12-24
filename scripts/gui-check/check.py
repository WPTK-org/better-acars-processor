#!/usr/bin/env python3
"""Browser check for the web interface.

It builds the program into a temporary folder, starts it on a free port with a made-up config
(testdata/gui/config.yaml) and a temporary config folder, signs in through the setup code file, and
drives the pages with Playwright. Screenshots and the program's log go outside the repository.
The exit code is not zero when any check fails.

    python scripts/gui-check/check.py                 # build, run every page
    python scripts/gui-check/check.py --only login    # one page
    python scripts/gui-check/check.py --binary PATH   # use a binary you built
    python scripts/gui-check/check.py --out DIR       # keep the screenshots in DIR

To add a page: write a function check_<page>(h) below that takes the Harness, add it to PAGE_CHECKS, and
describe it in scripts/gui-check/README.md. Inside, h.visit(...) opens a page in each theme and size with
the shared checks (console, content security policy, contrast, text, secrets) already applied, and
h.check(area, name, ok, detail) records one result.
"""
import argparse
import json
import math
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request
from contextlib import contextmanager, nullcontext
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import quote, urlparse

ROOT = Path(__file__).resolve().parents[2]
CONFIG = ROOT / "testdata" / "gui" / "config.yaml"

# Everything below is made up. The password only protects a program that lives for a minute.
PASSWORD = "correct horse battery staple 9"
SECRET_MARKER = "MADE-UP-SECRET-TOKEN"  # in testdata/gui/config.yaml, in a webhook address
XSS_TAG = "<img src=x onerror=alert(1)>"  # the Tag of the config's third source
XSS_TEXTS = ['<img src=x onerror=alert(1)>', '"><script>alert(2)</script>']

THEMES = ["light", "dark"]
SIZES = {"desktop": (1280, 800), "phone": (390, 844)}


# ---------- Results ----------


class Report:
    def __init__(self):
        self.rows = []  # (area, name, ok, detail)
        self.started = time.time()

    def add(self, area, name, ok, detail=""):
        self.rows.append((area, name, bool(ok), detail))
        print(f"{time.time() - self.started:6.1f}s " + ("ok    " if ok else "FAIL  ") + f"{area}: {name}" + (f"  [{detail}]" if detail and not ok else ""), flush=True)

    @property
    def failed(self):
        return [r for r in self.rows if not r[2]]

    def summary(self):
        areas = {}
        for area, _, ok, _ in self.rows:
            passed, total = areas.get(area, (0, 0))
            areas[area] = (passed + (1 if ok else 0), total + 1)
        lines = ["", "gui-check summary"]
        for area, (passed, total) in areas.items():
            lines.append(f"  {area:<12} {passed}/{total} passed")
        lines.append(f"  {'total':<12} {len(self.rows) - len(self.failed)}/{len(self.rows)} passed")
        for area, name, _, detail in self.failed:
            lines.append(f"  FAILED {area}: {name}" + (f" -- {detail}" if detail else ""))
        return "\n".join(lines)


# ---------- The program ----------


def free_port(kind=socket.SOCK_STREAM, avoid=()):
    """A port the system hands out now, other than the numbers in avoid. The program binds it a moment later."""
    while True:
        with socket.socket(socket.AF_INET, kind) as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        if str(port) not in avoid:
            return port


def go_env():
    env = dict(os.environ)
    # A stray quote in PATH hides go from some tools on this kind of machine.
    env["PATH"] = env.get("PATH", "").replace('"', "")
    return env


def build(binary):
    print(f"building {binary}", flush=True)
    subprocess.run(["go", "build", "-p", "2", "-o", str(binary), "."], cwd=ROOT, env=go_env(), check=True)


def no_outside():
    """The environment for the program under test: a proxy that refuses, so that it reaches nothing but this computer. A step
    that sends looks for a photo of the aircraft at planespotters.net. Go asks no proxy for an address of this computer."""
    global OUTSIDE
    if OUTSIDE is None:
        import threading
        from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

        class Refuse(BaseHTTPRequestHandler):
            def do_CONNECT(self):
                self.send_error(403)

            do_GET = do_POST = do_CONNECT

            def log_message(self, *args):
                pass

        OUTSIDE = ThreadingHTTPServer(("127.0.0.1", 0), Refuse)
        threading.Thread(target=OUTSIDE.serve_forever, daemon=True).start()
    proxy = f"http://127.0.0.1:{OUTSIDE.server_address[1]}"
    return {**os.environ, "HTTPS_PROXY": proxy, "HTTP_PROXY": proxy, "NO_PROXY": ""}


OUTSIDE = None  # the proxy of no_outside, made once


class Program:
    """One run of the built program, over its own config folder."""

    # What went wrong with a program and is on no page, and the logs of all of them: programs_ended records both.
    trouble = []
    logs = []

    def __init__(self, binary, folder, log_path, config_text=None, files=None):
        self.folder = Path(folder)
        self.folder.mkdir(parents=True, exist_ok=True)
        self.port = free_port()
        text = config_text if config_text is not None else CONFIG.read_text(encoding="utf-8")
        # Every placeholder is swapped in one pass, and no free port is one of the placeholders, so a port is never
        # rewritten a second time.
        kinds = {"5550": socket.SOCK_DGRAM, "5555": socket.SOCK_STREAM, "5557": socket.SOCK_STREAM}
        self.ports = {}
        for name, kind in kinds.items():
            taken = {str(self.port), *(str(p) for p in self.ports.values())}
            self.ports[name] = free_port(kind, avoid=taken | set(kinds))
        text = re.sub(r"\bPort:\s*(5550|5555|5557)\b", lambda m: f"Port: {self.ports[m.group(1)]}", text)
        if re.search(r"\bPort:\s*(5550|5555|5557)\b", text):
            raise RuntimeError("the made-up config still holds a placeholder port; its Port lines are not written as 'Port: 5550'")
        (self.folder / "config.yaml").write_text(text, encoding="utf-8")
        for name, content in (files or {}).items():
            (self.folder / name).write_text(content, encoding="utf-8")
        self.binary, self.log_path = binary, Path(log_path)
        Program.logs.append(self.log_path)
        self.base = f"http://127.0.0.1:{self.port}"
        self.log = self.proc = None
        self.start()

    def start(self):
        """Starts the program over the same folder and the same port: the first time, and again after a stop."""
        self.log = open(self.log_path, "a", encoding="utf-8")
        try:
            self.proc = subprocess.Popen(
                [str(self.binary), "-c", str(self.folder / "config.yaml"), "-listen", f"127.0.0.1:{self.port}"],
                stdout=self.log, stderr=subprocess.STDOUT, cwd=self.folder, env=no_outside(),
            )
        except BaseException:
            self.log.close()
            raise

    def wait_ready(self, seconds=30):
        deadline = time.time() + seconds
        while time.time() < deadline:
            if self.proc.poll() is not None:
                raise RuntimeError(f"the program exited with {self.proc.returncode}; see its log")
            try:
                with urllib.request.urlopen(self.base + "/api/session", timeout=2) as r:
                    return json.loads(r.read())
            except OSError:
                time.sleep(0.2)
        raise RuntimeError("the program did not answer in time")

    def setup_code(self):
        """The code in setup-code.txt, once two reads in a row agree and look like a code: the file may be half written."""
        path = self.folder / "setup-code.txt"
        deadline = time.time() + 10
        last = None
        while time.time() < deadline:
            try:
                text = path.read_text(encoding="utf-8").strip()
            except OSError:
                text = ""
            if text and text == last and re.fullmatch(r"[A-Z0-9]{4}(-[A-Z0-9]{4}){3}", text):
                return text
            last = text
            time.sleep(0.1)
        raise RuntimeError(f"{path} was not written with a setup code in 10 seconds")

    def send_udp(self, payload):
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
            s.sendto(payload.encode(), ("127.0.0.1", int(self.ports["5550"])))

    def stop(self):
        if self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(10)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                Program.trouble.append(f"{self.log_path.name}: killed, as it did not stop in 10 seconds")
                self.proc.wait(10)  # its folder cannot be removed while it runs
        elif self.log:  # not stopped here before
            Program.trouble.append(f"{self.log_path.name}: ended by itself with {self.proc.returncode}")
        if self.log:
            self.log.close()
            self.log = None


# What a program's log says of a panic: the runtime's words, the web server's for a request (it catches that one), and the
# program's own where it catches one and goes on: over a message, a saved message, a line and a job (internal/app). No
# check makes one on purpose.
PANIC = re.compile(r"^panic: |^fatal error: |\bgoroutine \d+ \[running\]|\bpanic serving\b|\bpanic while\b|: panic: |\bunexpected error\b")


def programs_ended(report):
    """No page shows that a program had to be killed, or that it had a panic and went on."""
    report.add("programs", f"each of the {len(Program.logs)} programs ran until it was stopped, and stopped when asked", bool(Program.logs) and not Program.trouble, "; ".join(Program.trouble))
    panics = [f"{path.name}: {line}" for path in Program.logs for line in path.read_text(encoding="utf-8", errors="replace").splitlines()
              if PANIC.search(line)]
    report.add("programs", "no program's log has a panic in it", bool(Program.logs) and not panics, "; ".join(panics[:3]))


# ---------- What the browser saw ----------


class Watch:
    """Everything one browser context did that a page must not: errors, refused loads, dialogs, other sites."""

    def __init__(self, base):
        self.base = base
        self.console = []
        self.dialogs = []
        self.external = []
        self.bodies = []  # (url, text) of every text answer from the program

    def attach(self, ctx):
        # The browser reports a policy violation as an event on the document: keep the list on the window.
        ctx.add_init_script(
            "window.__csp = []; document.addEventListener('securitypolicyviolation', e => window.__csp.push(e.violatedDirective + ' ' + e.blockedURI));"
        )

        def on_page(page):
            page.on("console", lambda m: self.console.append(f"{m.type}: {m.text}" + (f" [{m.location.get('url', '')}]" if m.type == "error" else "")) if m.type in ("error", "warning") else None)
            page.on("pageerror", lambda e: self.console.append(f"pageerror: {e}"))
            page.on("dialog", self._dialog)
            page.on("request", self._request)
            page.on("response", self._response)

        ctx.on("page", on_page)

    def _dialog(self, dialog):
        self.dialogs.append(dialog.message)
        dialog.dismiss()

    def _request(self, request):
        if not request.url.startswith(self.base) and not request.url.startswith("data:"):
            self.external.append(request.url)

    def _response(self, response):
        if not response.url.startswith(self.base):
            return
        kind = response.headers.get("content-type", "")
        if any(t in kind for t in ("html", "javascript", "css", "json", "svg", "text/plain")):
            try:
                self.bodies.append((response.url, response.text()))
            except Exception:  # a redirect or a closed page has no body
                pass


# Contrast, in the page: for each element with its own text, the ratio of its colour over what is behind it.
# Colours come back from the browser as rgb() or color(srgb ...) for most tokens; any other CSS colour (oklch,
# oklab, display-p3, lab) is read through a 1 by 1 canvas. An element behind an image or a gradient is skipped (and
# counted), as is a disabled control. A colour that cannot be read by either way is reported, with its element, and
# fails the check: a skipped text must never look like a passed one.
CONTRAST_JS = r"""
() => {
  const canvas = document.createElement('canvas');
  canvas.width = canvas.height = 1;
  const g = canvas.getContext('2d', { willReadFrequently: true });
  const viaCanvas = (c) => {
    // A string the canvas does not understand leaves the fill style as it was: try it over two different ones.
    g.fillStyle = '#000'; g.fillStyle = c; const a = g.fillStyle;
    g.fillStyle = '#fff'; g.fillStyle = c; const b = g.fillStyle;
    if (a !== b) return null;
    g.clearRect(0, 0, 1, 1); g.fillStyle = c; g.fillRect(0, 0, 1, 1);
    const d = g.getImageData(0, 0, 1, 1).data;
    return [d[0], d[1], d[2], d[3] / 255];
  };
  const parse = (c) => {
    let m = c.match(/^rgba?\(([^)]+)\)$/);
    if (m) { const p = m[1].split(/[ ,/]+/).filter(Boolean).map(Number); return [p[0], p[1], p[2], p.length > 3 ? p[3] : 1]; }
    m = c.match(/^color\(srgb ([^)]+)\)$/);
    if (m) { const p = m[1].split(/[ /]+/).filter(Boolean).map(Number); return [p[0] * 255, p[1] * 255, p[2] * 255, p.length > 3 ? p[3] : 1]; }
    return viaCanvas(c);
  };
  const name = (el) => el.tagName.toLowerCase() + '.' + el.className;
  const over = (top, bottom) => {
    const a = top[3] + bottom[3] * (1 - top[3]);
    return [0, 1, 2].map((i) => (top[i] * top[3] + bottom[i] * bottom[3] * (1 - top[3])) / (a || 1)).concat([a]);
  };
  const lum = (c) => {
    const f = (v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); };
    return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2]);
  };
  const background = (el) => {
    const layers = [];
    for (let e = el; e; e = e.parentElement) {
      const cs = getComputedStyle(e);
      if (cs.backgroundImage !== 'none') return { image: name(e) };
      const c = parse(cs.backgroundColor);
      if (!c) return { unparsed: name(e) + ' background ' + cs.backgroundColor };
      if (c[3] > 0) { layers.push(c); if (c[3] >= 1) break; }
    }
    let base = [255, 255, 255, 1];
    for (let i = layers.length - 1; i >= 0; i--) base = over(layers[i], base);
    return base;
  };
  const bad = [];
  const unparsed = [];
  let skippedImages = 0;
  let checked = 0;
  for (const el of document.body.querySelectorAll('*')) {
    const own = [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim());
    if (!own || el.closest('[hidden], .visually-hidden') || el.disabled || el.closest(':disabled')) continue;
    const r = el.getBoundingClientRect();
    if (!r.width || !r.height) continue;
    const cs = getComputedStyle(el);
    if (cs.visibility === 'hidden' || cs.display === 'none') continue;
    const bg = background(el);
    if (bg && bg.image) { skippedImages++; continue; } // a real image or gradient: the person's eye is the check
    if (bg && bg.unparsed) { unparsed.push(bg.unparsed); continue; }
    const fg0 = parse(cs.color);
    if (!fg0) { unparsed.push(name(el) + ' color ' + cs.color); continue; }
    const fg = over(fg0, bg);
    const l1 = lum(fg), l2 = lum(bg);
    const ratio = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
    const size = parseFloat(cs.fontSize), bold = parseInt(cs.fontWeight, 10) >= 600;
    const need = size >= 24 || (size >= 18.66 && bold) ? 3 : 4.5;
    checked++;
    if (ratio < need) bad.push(el.tagName.toLowerCase() + '.' + el.className + ' "' + el.textContent.trim().slice(0, 30) + '" ' + ratio.toFixed(2) + ' < ' + need);
  }
  return { checked, bad: bad.slice(0, 8), unparsed: unparsed.slice(0, 8), skippedImages };
}
"""

# Targets: every control that is on screen is at least `min` px wide and high: 24 on a desktop, 44 on a phone. A link
# inside a sentence is exempt, and so is the skip link (.ui-skip: it is off screen until it has focus, and then it is a
# button like the rest, so it is measured only by the keyboard check of the first Tab stop).
TARGETS_JS = r"""
(min) => {
  const small = [];
  for (const el of document.querySelectorAll('a, button, input, select, textarea, summary')) {
    if (el.closest('[hidden], .visually-hidden') || el.classList.contains('ui-skip')) continue;
    // A row button of a card list stretches over its whole card (::after), so the card is the target.
    const covers = el.classList.contains('ui-rowbtn') && getComputedStyle(el, '::after').content !== 'none' && el.closest('tr');
    // A switch or a box inside its label: the label is the target, as a click on its words works too.
    const label = (el.type === 'checkbox' || el.type === 'radio') && el.closest('label');
    const r = (covers || label || el).getBoundingClientRect();
    if (!r.width || !r.height || r.bottom < 0 || r.right < 0) continue;
    const inline = el.tagName === 'A' && getComputedStyle(el).display === 'inline' && el.closest('p, li > span');
    if (inline) continue;
    if (r.width < min || r.height < min) small.push(el.tagName.toLowerCase() + '.' + el.className + ' ' + Math.round(r.width) + 'x' + Math.round(r.height));
  }
  return small.slice(0, 8);
}
"""

# Scroll regions: something placed out of the flow inside a region that scrolls (a .visually-hidden label of a row) must
# be placed against that region. Placed against the page it does not scroll with its row, and it makes the page as tall
# as the region's whole content: an empty stretch under the last thing on the page.
ESCAPED_JS = r"""
() => {
  const scrolls = (el) => { const cs = getComputedStyle(el); return /auto|scroll|clip/.test(cs.overflowX + ' ' + cs.overflowY); };
  const name = (el) => el.tagName.toLowerCase() + (el.classList.length ? '.' + [...el.classList].join('.') : '');
  const found = new Set();
  for (const el of document.querySelectorAll('body *')) {
    if (getComputedStyle(el).position !== 'absolute') continue;
    const against = el.offsetParent; // null: not drawn
    if (!against) continue;
    for (let up = el.parentElement; up && up !== against; up = up.parentElement) {
      if (scrolls(up)) { found.add(name(up) + ' does not hold its ' + name(el)); break; }
    }
  }
  return [...found].slice(0, 8);
}
"""


def schema_words():
    """Option names that a page must not show: the CamelCase keys of the schema, which no sentence contains."""
    schema = json.loads((ROOT / "schema.json").read_text(encoding="utf-8"))
    names = set()

    def walk(node):
        if isinstance(node, dict):
            for key, value in node.items():
                if key == "properties" and isinstance(value, dict):
                    names.update(value.keys())
                walk(value)
        elif isinstance(node, list):
            for value in node:
                walk(value)

    walk(schema)
    # A name with a second capital or a digit, six letters or more: "HasText", "ACARSHub". A plain word such as
    # "Transport" or "Host" can be part of a sentence, so it is left out.
    # "OpenAI" is a setting's name and also the company's name, which a sentence may use.
    names.discard("OpenAI")
    return sorted(n for n in names if len(n) >= 6 and re.fullmatch(r"[A-Z][a-z0-9]*[A-Z0-9][A-Za-z0-9]*", n))


# ---------- The harness ----------


class Harness:
    def __init__(self, report, program, browser, out, binary, tmp):
        self.report = report
        self.program = program
        self.binary = binary  # the built program: check_login starts a second one with an unreadable login file
        self.tmp = tmp
        self.base = program.base
        self.browser = browser
        self.out = Path(out)
        self.storage = None  # the signed-in browser state, once login has made it
        self.schema_words = schema_words()
        self.watches = []

    def check(self, area, name, ok, detail=""):
        self.report.add(area, name, ok, detail)

    @contextmanager
    def context(self, theme="light", size="desktop", signed_in=True, **kwargs):
        width, height = SIZES[size] if isinstance(size, str) else size
        ctx = self.browser.new_context(
            viewport={"width": width, "height": height}, color_scheme=theme,
            storage_state=self.storage if signed_in else None, **kwargs,
        )
        watch = Watch(self.base)
        watch.attach(ctx)
        self.watches.append(watch)
        try:
            yield ctx, watch
        finally:
            # A page may still be asking for something a case answers itself (a route that fetches and changes the
            # answer). Closed under it, that handler fails with "Response has been disposed", and the error comes out of
            # the next call made here, in another case. The routes are taken away first, with their late errors.
            for page in ctx.pages:
                try:
                    page.unroute_all(behavior="ignoreErrors")
                except Exception:
                    pass  # the page is gone already
            ctx.close()

    def shot(self, page, name):
        path = self.out / f"{name}.png"
        page.screenshot(path=str(path), full_page=True)
        return path

    # The checks every page gets, in every theme and size.
    def audit(self, area, page, watch, label, phone, errors_before=0, expect_overflow=False):
        # Not "networkidle": the event stream is a request that never ends.
        page.wait_for_load_state("load")
        # A page whose text goes on changing (a count, a clock) is looked at as it is; one that is still waiting is not drawn.
        self.check(area, f"{label}: no skeleton is left", at_rest(page) or not page.evaluate(SKELETON_JS), "the page still waits for what it shows")
        new_console = watch.console[errors_before:]
        self.check(area, f"{label}: no console error or warning", not new_console, "; ".join(new_console[:3]))
        csp = page.evaluate("window.__csp || []")
        self.check(area, f"{label}: no content security policy violation", not csp, "; ".join(csp[:3]))
        self.check(area, f"{label}: nothing loaded from another site", not watch.external, ", ".join(watch.external[:3]))
        self.check(area, f"{label}: no dialog opened", not watch.dialogs, "; ".join(watch.dialogs[:3]))
        injected = page.evaluate("document.querySelectorAll('img[src=\"x\"], script:not([src])').length")
        self.check(area, f"{label}: made-up markup in data is text, not elements", injected == 0, f"{injected} injected")
        overflow = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
        self.check(area, f"{label}: no sideways scrolling", overflow <= 1, f"{overflow}px too wide")
        escaped = page.evaluate(ESCAPED_JS)
        self.check(area, f"{label}: a scroll region holds what is in it", not escaped, "; ".join(escaped))
        below = page.evaluate("document.documentElement.scrollHeight - Math.max(window.innerHeight, Math.ceil(document.body.getBoundingClientRect().bottom + window.scrollY))")
        self.check(area, f"{label}: the page ends where its content ends", below <= 1, f"{below}px of nothing below")
        contrast = page.evaluate(CONTRAST_JS)
        self.check(
            area, f"{label}: contrast ({contrast['checked']} texts, {contrast['skippedImages']} over images)",
            not contrast["bad"] and not contrast["unparsed"] and contrast["checked"] > 0,
            "; ".join(contrast["bad"] + ["colour not read: " + u for u in contrast["unparsed"]]),
        )
        small = page.evaluate(TARGETS_JS, 44 if phone else 24)
        self.check(area, f"{label}: targets big enough", not small, "; ".join(small))
        text = page.evaluate("document.body.innerText")
        # A value that was never set, drawn as a word: JavaScript turns null, undefined, NaN and an object into these.
        stray = sorted({m.group(0) for m in re.finditer(r"\b(?:null|undefined|NaN)\b|\[object \w+\]", text)})
        self.check(area, f"{label}: no stray null, undefined, NaN or [object Object] in the text", not stray, ", ".join(stray))
        found = [w for w in self.schema_words if re.search(rf"\b{re.escape(w)}\b", text)]
        self.check(area, f"{label}: no option name in the text", not found, ", ".join(found[:5]))
        self.check(area, f"{label}: 'Ground station', never 'Tower'", not re.search(r"\bTower\b", text))
        leaked = [u for u, body in watch.bodies if SECRET_MARKER in body]
        self.check(area, f"{label}: no secret in the page or its files", not leaked, ", ".join(leaked[:3]))

    @contextmanager
    def visit(self, area, path, name, signed_in=True, themes=THEMES, sizes=("desktop", "phone"), **audit_args):
        """Opens path in each theme and size, runs the shared checks, and yields (page, watch, label) for the
        page's own checks. Screenshots are named <name>-<theme>-<size>.png."""
        pages = []
        try:
            for theme in themes:
                for size in sizes:
                    ctx_manager = self.context(theme, size, signed_in)
                    ctx, watch = ctx_manager.__enter__()
                    pages.append((ctx_manager, ctx, watch, theme, size))
            yield [self._open(area, p, path, name, **audit_args) for p in pages]
        finally:
            for ctx_manager, *_ in pages:
                ctx_manager.__exit__(None, None, None)

    def _open(self, area, entry, path, name, **audit_args):
        _, ctx, watch, theme, size = entry
        page = ctx.new_page()
        before = len(watch.console)
        page.goto(self.base + path)
        label = f"{name} {theme} {size}"
        need(self, area, f"{label}: the page is drawn", page.locator("main#main"))
        return Opened(self, area, page, watch, label, size == "phone", before, theme, size, name, audit_args)

    def api(self, ctx, path):
        response = ctx.request.get(self.base + path)
        return response.status, (response.json() if "json" in response.headers.get("content-type", "") else response.text())


class Opened:
    """One page open in one theme and size."""

    def __init__(self, h, area, page, watch, label, phone, before, theme, size, name, audit_args):
        self.h, self.area, self.page, self.watch, self.label, self.phone = h, area, page, watch, label, phone
        self.before, self.theme, self.size, self.name, self.audit_args = before, theme, size, name, audit_args

    def audit(self, suffix=""):
        self.h.audit(self.area, self.page, self.watch, self.label + suffix, self.phone, self.before, **self.audit_args)
        self.h.shot(self.page, f"{self.name}{suffix}-{self.theme}-{self.size}")

    def check(self, name, ok, detail=""):
        self.h.check(self.area, f"{self.label}: {name}", ok, detail)


# ---------- Page checks ----------


def appears(locator, timeout=5000):
    """True when the locator shows within the time; False on a timeout. A failed wait is a failed check, not a crash."""
    try:
        locator.wait_for(timeout=timeout)
        return True
    except Exception as err:
        if type(err).__name__ != "TimeoutError":
            raise
        return False


def goes_to(page, pattern, timeout=5000):
    """True when the address comes to match the pattern (a regular expression) within the time."""
    try:
        page.wait_for_url(re.compile(pattern), timeout=timeout)
        return True
    except Exception as err:
        if type(err).__name__ != "TimeoutError":
            raise
        return False


def need(h, area, name, locator, timeout=15000):
    """A wait that must succeed, recorded as a check: True when the locator shows. On False the caller stops what it
    was doing (return or continue), so one slow page is a failed line in the summary and not an exception."""
    ok = appears(locator, timeout)
    h.check(area, name, ok)
    return ok


def need_url(h, area, name, page, pattern, timeout=15000):
    """The same for an address that must come to match the pattern."""
    ok = goes_to(page, pattern, timeout)
    h.check(area, name, ok, page.url)
    return ok


def until(page, expression, timeout=8000):
    """True when the JavaScript expression comes to be true in the page within the time. It is asked with evaluate,
    not wait_for_function: the page's content security policy forbids the eval that wait_for_function uses."""
    deadline = time.time() + timeout / 1000
    while True:
        try:
            if page.evaluate(expression):
                return True
        except Exception as err:
            # The page is going somewhere else: ask again on the page it arrives at.
            if "context was destroyed" not in str(err) and "navigation" not in str(err):
                raise
        if time.time() >= deadline:
            return False
        page.wait_for_timeout(100)


# A skeleton that is shown. The shell keeps one hidden on every page, for a slow start.
SKELETON_JS = "[...document.querySelectorAll('.skel')].some((e) => e.checkVisibility())"


def at_rest(page, timeout=5000):
    """Waits until the page is drawn: no skeleton is on it, and it is the same three times running (text, size, focus). False
    when it did not come to that in the time: a skeleton is left, or its text goes on changing."""
    look = "() => " + SKELETON_JS + """ ? null : [document.body.innerText, document.body.scrollHeight, document.body.scrollWidth,
      [...document.querySelectorAll('*')].indexOf(document.activeElement)].join('|')"""
    deadline = time.time() + timeout / 1000
    last, same = page.evaluate(look), 0
    while same < 2 and time.time() < deadline:
        page.wait_for_timeout(100)
        now = page.evaluate(look)
        same = same + 1 if now is not None and now == last else 0
        last = now
    return same >= 2


def motion_check(h, area, program, path):
    """What moves on a page is its skeleton, which is there while what it shows is awaited, and the icon of a button that is
    at work: they move, and they do not for a person who asked for less motion. The skeleton is drawn still by its own rule;
    the icon tells that the rule for everything else is there. program is the harness of the program that has the page."""
    running, icon = {}, {}
    for wish in ("no-preference", "reduce"):
        with program.context(reduced_motion=wish) as (ctx, _):
            page = ctx.new_page()
            page.route(re.compile(r"/api/(config|replay)$"), lambda route: None)  # never answered
            page.goto(program.base + path)
            drawn = appears(page.locator("#page .skel").first, 15000)
            running[wish] = page.evaluate("document.getAnimations().filter((a) => a.playState === 'running').length") if drawn else None
            icon[wish] = page.evaluate("""() => {
              const button = document.createElement('button');
              button.className = 'btn';
              button.setAttribute('aria-busy', 'true');
              const svg = button.appendChild(document.createElementNS('http://www.w3.org/2000/svg', 'svg'));
              svg.setAttribute('class', 'i');
              document.getElementById('page').append(button);
              const name = getComputedStyle(svg).animationName;
              button.remove();
              return name;
            }""")
    h.check(area, f"{path}: the skeleton moves, and nothing does under prefers-reduced-motion", bool(running["no-preference"]) and running["reduce"] == 0, str(running))
    h.check(area, f"{path}: the icon of a busy button turns, and does not under prefers-reduced-motion", icon["no-preference"] not in ("none", "") and icon["reduce"] == "none", str(icon))


def in_main(page, text, **kwargs):
    """A sentence on the page itself. The hidden live region (#ui-live) repeats what it announced: it is not the page."""
    return page.locator("#main").get_by_text(text, **kwargs)


def told_applied(page, timeout=40000):
    """Waits until the news of an Apply that is done has reached the page: its draft bar says so. The page has asked by then
    for everything it reads again because of the new run."""
    return until(page, """!!document.querySelector('.ui-draftbar[data-state="applied"]')""", timeout)


def fill_setup(page, code, password, repeat=None):
    page.get_by_label("Setup code").fill(code)
    page.get_by_label("New password", exact=True).fill(password)
    page.get_by_label("Repeat password").fill(password if repeat is None else repeat)
    page.get_by_role("button", name="Set password").click()


def check_login(h):
    """Setup with the code from setup-code.txt, the wrong tries, login, `next`, the wait after too many tries, and
    the blocked state. This is where the signed-in browser state comes from."""
    area = "login"
    program = h.program
    code = program.setup_code()
    # 1. A page of the interface, with no session and no password yet, goes to the login page and keeps where it was.
    with h.context(signed_in=False) as (ctx, watch):
        page = ctx.new_page()
        page.goto(h.base + "/pipeline?step=s1")
        if not need_url(h, area, "a page with no session goes to /login", page, r"/login\?"):
            return
        h.check(area, "a page with no session goes to /login with next", "next=%2Fpipeline%3Fstep%3Ds1" in page.url, page.url)
        if not need(h, area, "no password yet: the setup form is drawn", page.get_by_role("heading", name="Set a password")):
            return
        h.check(area, "no password yet: the setup form", page.get_by_label("Setup code").is_visible())
        h.check(area, "no password yet: the tab is named for what the form does", page.title().startswith("Set a password"), page.title())
        h.audit(area, page, watch, "setup form", False)
        h.shot(page, "login-setup-form")
        # 2. Mistakes are said in words, next to the field, and nothing is sent for what can be seen at once.
        page.get_by_role("button", name="Set password").click()
        h.check(area, "an empty code is said so", in_main(page, "Enter the setup code.").is_visible())
        fill_setup(page, code, "short")
        h.check(area, "a short password is refused in words", in_main(page, "at least 12 characters").first.is_visible())
        fill_setup(page, code, PASSWORD, repeat=PASSWORD + "x")
        h.check(area, "two different passwords are refused in words", in_main(page, "The two passwords are not the same.").is_visible())
        fill_setup(page, "AAAA-AAAA-AAAA-AAAA", PASSWORD)
        # The program waits before it answers a wrong code, and hashes first: on a busy machine that is more than the usual 5 s.
        h.check(area, "a wrong code is refused in words", appears(in_main(page, "That code is not right"), 15000) and page.get_by_label("Setup code").get_attribute("aria-invalid") == "true")
        # 3. The right code and a password: the page goes where it was going.
        fill_setup(page, code, PASSWORD)
        landed = goes_to(page, r"/pipeline\?step=s1$", 15000)
        h.check(area, "setup with the code lands on the page asked for", landed and page.url.endswith("/pipeline?step=s1"), page.url)
        if not landed:
            return  # no session was made: h.storage stays empty, and main says why the other pages were not checked
        h.check(area, "the page asked for is drawn", appears(page.get_by_role("heading", name="Pipeline"), 10000))
        h.check(area, "setup-code.txt is deleted after setup", not (program.folder / "setup-code.txt").exists())
        state, _ = h.api(ctx, "/api/status")
        h.check(area, "the new session reads /api/status", state == 200, str(state))
        h.storage = ctx.storage_state()
    # 4. The login page: `next` is followed only inside this site. One login through the form with a good next. The
    # others ask a browser that is signed in: the page then goes on with the same function, without a slow password check.
    with h.context(signed_in=False) as (ctx, watch):
        page = ctx.new_page()
        page.goto(h.base + "/login?next=" + quote("/messages?q=a", safe=""))
        if not need(h, area, "the login form is drawn", page.get_by_role("heading", name="Log in")):
            return
        page.get_by_label("Password", exact=True).fill(PASSWORD)
        page.get_by_role("button", name=re.compile(r"^(Log in|Please wait)$")).click()
        left = goes_to(page, r"/messages\?q=a$", 20000)
        h.check(area, "login through the form with next=/messages?q=a goes there", left and page.url.removeprefix(h.base) == "/messages?q=a", page.url)
    # The values that must be refused go through the real form too: this is where an open redirect would show.
    for next_value in ["//evil.example", "https://evil.example", "javascript:alert(1)", "/\\evil.example"]:
        with h.context(signed_in=False) as (ctx, watch):
            page = ctx.new_page()
            page.goto(h.base + "/login?next=" + quote(next_value, safe=""))
            if not need(h, area, f"the login form is drawn for next={next_value}", page.get_by_role("heading", name="Log in")):
                continue
            page.get_by_label("Password", exact=True).fill(PASSWORD)
            page.get_by_role("button", name=re.compile(r"^(Log in|Please wait)$")).click()
            left = until(page, "!location.pathname.startsWith('/login')", 20000)
            where = page.url.removeprefix(h.base)
            h.check(area, f"login through the form with next={next_value} goes to /pipeline", left and where == "/pipeline", page.url)
            h.check(area, f"login through the form with next={next_value} stays on this site", page.url.startswith(h.base + "/"), page.url)
    for next_value, want in [
        ("//evil.example", "/pipeline"), ("https://evil.example", "/pipeline"), ("/\\evil.example", "/pipeline"),
        ("javascript:alert(1)", "/pipeline"), ("/messages?q=a", "/messages?q=a"), ("/login", "/pipeline"),
    ]:
        with h.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(h.base + "/login?next=" + quote(next_value, safe=""))
            left = until(page, "!location.pathname.startsWith('/login')", 10000)
            where = page.url.removeprefix(h.base)
            h.check(area, f"login with next={next_value} goes to {want}", left and where == want, where)
            h.check(area, f"login with next={next_value} stays on this site", page.url.startswith(h.base))
    # 5. Already logged in: the login page goes straight on.
    with h.context() as (ctx, watch):
        page = ctx.new_page()
        page.goto(h.base + "/login?next=%2Fsettings")
        h.check(area, "a signed-in browser on /login goes to next", goes_to(page, r"/settings$", 10000) and page.url.endswith("/settings"), page.url)
    # 5b. Two programs on one machine, reached on two ports under one host name, in ONE browser: the browser keeps
    # cookies by host name, not port, so each program's session cookie carries its port and neither signs the other out.
    cookie_two = Program(h.binary, h.tmp / "cookie-two", h.tmp / "cookie-two.log", config_text=EMPTY_CONFIG)
    try:
        try:
            cookie_two.wait_ready()
            code_two = cookie_two.setup_code()
        except RuntimeError as err:
            h.check(area, "a second program on another port is set up in the same browser", False, str(err))
            code_two = None
        if code_two is not None:
            with h.context() as (ctx, watch):
                answer = ctx.request.post(cookie_two.base + "/api/setup", data={"code": code_two, "password": PASSWORD})
                h.check(area, "a second program on another port is set up in the same browser", answer.status in (200, 204), str(answer.status))
                first, _ = h.api(ctx, "/api/status")
                second = ctx.request.get(cookie_two.base + "/api/status").status
                h.check(area, "two programs on two ports: the first is still signed in after the second signs in", first == 200, str(first))
                h.check(area, "two programs on two ports: the second is signed in", second == 200, str(second))
                ctx.request.post(cookie_two.base + "/api/logout", data={})
                h.check(area, "signing out of the second does not sign out the first", h.api(ctx, "/api/status")[0] == 200)
                h.check(area, "signing out of the second signs it out", ctx.request.get(cookie_two.base + "/api/status").status == 401)
    finally:
        cookie_two.stop()
    # 6. The login form, in both themes and sizes, then the wait after too many wrong tries.
    for theme in THEMES:
        for size in ("desktop", "phone"):
            with h.context(theme, size, signed_in=False) as (ctx, watch):
                page = ctx.new_page()
                page.goto(h.base + "/login")
                if not need(h, area, f"login {theme} {size}: the form is drawn", page.get_by_role("heading", name="Log in")):
                    continue
                h.audit(area, page, watch, f"login {theme} {size}", size == "phone")
                h.shot(page, f"login-{theme}-{size}")
    with h.context(signed_in=False) as (ctx, watch):
        page = ctx.new_page()
        page.goto(h.base + "/login")
        if not need(h, area, "the login form is drawn for the wrong tries", page.get_by_role("heading", name="Log in")):
            return
        submit = page.get_by_role("button", name=re.compile(r"^(Log in|Please wait)$"))
        summary = page.locator("#summary")

        def try_password():
            page.get_by_label("Password", exact=True).fill("wrong password here")
            submit.click()
            # The answer is in when the button is no longer busy; this does not depend on how fast the program is.
            until(page, "!document.querySelector('form button[type=submit]').hasAttribute('aria-busy')", 15000)

        # The first wrong try is held in flight, to see the page while it waits: on a busy machine the answer can take
        # seconds, and a button that is off with nothing said is what an earlier run of this check once caught.
        held = []
        # Everything the live region ever holds is kept, so the sentence can be shown to have been there before it is gone.
        page.evaluate("""() => {
          window.__said = [];
          new MutationObserver(() => { const el = document.getElementById('ui-live'); if (el && el.textContent) window.__said.push(el.textContent); })
            .observe(document.body, { childList: true, subtree: true, characterData: true });
        }""")
        page.route("**/api/login", lambda route: held.append(route))
        page.get_by_label("Password", exact=True).fill("wrong password here")
        submit.click()
        until(page, "document.querySelector('form button[type=submit]').hasAttribute('aria-busy')", 5000)
        h.check(area, "while a try is out the button is off and says 'Please wait'",
                submit.get_attribute("aria-disabled") == "true" and submit.inner_text() == "Please wait" and len(held) == 1, f"{submit.inner_text()!r} {len(held)}")
        for route in held:
            route.continue_()
        page.unroute("**/api/login")
        until(page, "!document.querySelector('form button[type=submit]').hasAttribute('aria-busy')", 15000)
        h.check(area, "one wrong password is said in words", appears(in_main(page, "That password is not right.").first, 2000))
        seen = None
        for _ in range(12):
            if summary.get_by_text(re.compile(r"Too many tries\. Try again in")).count():
                break
            try_password()
        wait = summary.get_by_text(re.compile(r"Too many tries\. Try again in"))
        if appears(wait, 5000):
            seen = wait.inner_text()
        # Read the state first: the wait is 30 s, and a screenshot on a busy machine can take long. The words are read
        # from #summary only, and the button is read in the same breath: a button that is off for a request in flight
        # says "Please wait", so it is never off with nothing said.
        disabled = submit.get_attribute("aria-disabled") == "true"
        still = summary.inner_text()
        h.shot(page, "login-wait")
        h.check(area, "too many wrong tries show the wait in plain words", bool(seen and re.search(r"in \d+ seconds?\.", seen)), str(seen))
        h.check(area, "during the wait the button is off and the words stay on screen", disabled and "Too many tries" in still, f"{disabled} {still!r}")
        said = page.evaluate("window.__said")
        h.check(area, "the wait was announced in the live region", any("Too many tries" in t for t in said), str(said))
        emptied = until(page, "document.getElementById('ui-live').textContent === ''", 8000)
        h.check(area, "the live region does not keep the sentence it announced", emptied, page.locator("#ui-live").inner_text())
    # 6b. A setup form drawn before the password was set: the program answers already_set, the page says so and draws
    # the login form again by itself, and the button is free again there.
    with h.context(signed_in=False) as (ctx, watch):
        page = ctx.new_page()

        def says_setup(route):
            response = route.fetch()
            route.fulfill(response=response, json={"state": "setup"})

        page.route("**/api/session", says_setup)
        page.goto(h.base + "/login")
        if not need(h, area, "a setup form is drawn though a password is set", page.get_by_role("heading", name="Set a password")):
            return
        page.unroute("**/api/session")
        fill_setup(page, code, PASSWORD)
        h.check(area, "a setup form drawn too early says a password is already set", appears(in_main(page, "A password is already set. Log in with it."), 5000))
        h.check(area, "and draws the login form again by itself", appears(page.get_by_role("heading", name="Log in"), 6000))
        broken = [m for m in watch.console if m.startswith("pageerror")]
        h.check(area, "and the page threw no error doing it", not broken, str(broken))
    # 7. A login file that cannot be read: setup is blocked, and no form is offered.
    blocked = Program(h.binary, h.tmp / "blocked", h.tmp / "blocked.log", files={"auth.json": "this is not json"})
    try:
        blocked.wait_ready()
        with h.browser.new_context() as ctx:
            page = ctx.new_page()
            page.goto(blocked.base + "/login")
            h.check(area, "an unreadable login file shows 'Setup is blocked'", appears(page.get_by_role("heading", name="Setup is blocked")))
            h.check(area, "and offers no form", page.get_by_label("Setup code").count() == 0)
    finally:
        blocked.stop()


def check_pipeline(h):
    """The shell: top bar, navigation, sources line, in both themes and sizes, with the made-up message in."""
    area = "pipeline"
    with h.visit(area, "/pipeline", "pipeline") as opened:
        for o in opened:
            if not (need(h, area, f"{o.label}: the heading is drawn", o.page.get_by_role("heading", name="Pipeline"))
                    and need(h, area, f"{o.label}: the sources are drawn", o.page.locator(".ui-sources-list li").first)
                    and need(h, area, f"{o.label}: the steps are drawn", o.page.locator(".ui-steps .ui-step").first)):
                continue
            o.page.wait_for_selector(".ui-steps .ui-step")
            o.audit()
            o.check("the top bar names the program", o.page.locator(".ui-topbar-name").inner_text() == "better-acars-processor")
            status = o.page.locator(".ui-topbar-status").inner_text()
            o.check("the top bar says ACARS and VDL2 are up and the third source is not", "ACARS, VDL2 connected" in status and "not connected" in status, status)
            if o.phone:
                o.check("on a phone the tab bar is the navigation", o.page.locator(".ui-tabbar").is_visible() and not o.page.locator(".ui-topbar-pages").is_visible())
                links = o.page.locator(".ui-tabbar a").all_inner_texts()
            else:
                o.check("on a desktop the top bar holds the navigation", o.page.locator(".ui-topbar-pages").is_visible() and not o.page.locator(".ui-phonebar").is_visible())
                links = o.page.locator(".ui-topbar-pages a").all_inner_texts()
            o.check("the four pages are linked, in order", links == ["Pipeline", "Replay", "Messages", "Settings"], str(links))
            o.check("the current page is marked", o.page.locator('[aria-current="page"]').first.inner_text() == "Pipeline")
            sources = o.page.locator(".ui-sources-list").inner_text()
            o.check("sources say Listening, Connected or Not connected in words", "Listening" in sources and "Not connected" in sources, sources)
            # The total ("N received") is on the Sources heading row at every width, never under the last source.
            title, count = o.page.locator(".ui-sources-title").bounding_box(), o.page.locator(".ui-sources-count").bounding_box()
            first_source = o.page.locator(".ui-sources-list li").first.bounding_box()
            o.check("the total is on the Sources heading row, above the sources",
                    abs((count["y"] + count["height"] / 2) - (title["y"] + title["height"] / 2)) < 4 and count["y"] + count["height"] <= first_source["y"] + 1,
                    f"title {title}, total {count}, first source {first_source}")
            o.check("a source's tag is shown as text", o.page.locator(".ui-sources-name", has_text=XSS_TAG).count() == 1)
            o.check("the draft bar has a place to mount", o.page.locator("#draftbar-docked").count() == 1 and o.page.locator("#draftbar-phone").count() == 1)
            titles = o.page.locator(".ui-step-title").all_inner_texts()
            o.check("the steps are listed in order, each by what it does", titles == ["Has text", "JSON Lines file", "Text length at least 100,000", "Webhook"], str(titles))
            rows = o.page.locator(".ui-step-btn").all_inner_texts()
            o.check("each step shows what it did since start, in words", all(("sent" in r) or ("filtered" in r) for r in rows), str(rows))
            if not o.phone:
                o.check("the editor opens on the first step", o.page.locator(".ui-editor h2").first.inner_text() == "Has text")
            # Keyboard: the skip link is the first stop, and focus is visible.
            o.page.keyboard.press("Tab")
            first = o.page.evaluate("document.activeElement.textContent.trim()")
            outline = o.page.evaluate("getComputedStyle(document.activeElement).outlineStyle")
            o.check("the first Tab stop is 'Skip to content'", first == "Skip to content", first)
            o.check("focus is visible", outline != "none", outline)
            if o.phone:
                # On a phone the list comes first; a step opens its editor, and Back returns to the list.
                o.check("on a phone the list shows first and the editor not at all", o.page.locator(".ui-editor").is_hidden())
                o.page.locator(".ui-step-btn").first.click()
                o.page.locator(".ui-editor h2").wait_for()
                o.audit()
                o.check("a step opens its editor with Back", o.page.locator(".ui-editor h2").is_visible() and o.page.locator(".a-back").is_visible())
                o.page.locator(".a-back").click()
                o.check("Back returns to the list", o.page.locator(".ui-steps").is_visible() and o.page.locator(".ui-editor").is_hidden())
            else:
                o.check("the first step's form has Form and YAML", o.page.get_by_role("radio", name="YAML").count() == 1 and o.page.get_by_role("radio", name="Form").count() == 1)
    # 320 px, and 200% zoom (which is 640 px wide at the same device size).
    for width in (320, 640):
        with h.context(size=(width, 700)) as (ctx, watch):
            page = ctx.new_page()
            page.goto(h.base + "/pipeline")
            if not need(h, area, f"at {width} px the sources are drawn", page.locator(".ui-sources-list li").first):
                continue
            page.wait_for_selector(".ui-steps .ui-step")
            over = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
            h.check(area, f"at {width} px there is no sideways scrolling", over <= 1, f"{over}px")
            page.locator(".ui-step-btn", has_text="Webhook").click()
            page.locator(".ui-editor h2").wait_for()
            over = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
            h.check(area, f"at {width} px the editor has no sideways scrolling", over <= 1, f"{over}px")
            stored = " ".join(page.locator(".ui-secret-state").first.inner_text().split())
            h.check(area, f"at {width} px a stored address says where it points, and nothing of its path", "Stored: http://127.0.0.1:9/…" in stored and "/hook" not in stored and SECRET_MARKER not in stored, stored)
    # One made-up message, sent before the other names are audited, so /messages holds a message with a send row and the
    # check for a config name in the text can see its trace (a whole run did, a run of this page alone did not).
    with h.context() as (ctx, _):
        # The third source is made to be down, so only the first (the UDP one the message goes to) is waited for.
        poll(lambda: h.api(ctx, "/api/status")[1]["sources"][0]["state"] == "listening", 30)
    h.program.send_udp(acars_line(".N00090", "XX0090", "MADE UP SHELL REPORT"))
    kept = wait_for_messages(h, 1)
    h.check(area, "the program kept the made-up message for /messages", len(kept) >= 1, str(len(kept)))
    asked = "/messages?msg=" + kept[0]["id"] if kept else "/messages"
    # The same shell for every other name the program serves.
    with h.context() as (ctx, watch):
        page = ctx.new_page()
        for path, title in [("/replay", "Replay"), ("/messages", "Messages"), ("/settings", "Settings")]:
            before = len(watch.console)
            page.goto(h.base + (asked if path == "/messages" else path))
            if not need(h, area, f"{path} draws its heading", page.get_by_role("heading", name=title, exact=True)):
                continue
            if path == "/messages":
                page.locator(".m-panel .ui-trace > li").first.wait_for()

            h.check(area, f"{path} draws the shell with its title", page.locator(".ui-topbar").count() == 1 and page.title().startswith(title), page.title())
            # The shared checks too, so a word that must never be drawn (a stray "null") is caught on a page that is
            # not the Pipeline: the sources line exists on Pipeline only, and a page without it is where it went wrong.
            h.audit(area, page, watch, f"{path} light desktop", False, before)
        page.goto(h.base + "/")
        page.wait_for_url(re.compile(r"/pipeline$"))
        h.check(area, "/ goes to /pipeline", goes_to(page, r"/pipeline$") and page.url.endswith("/pipeline"), page.url)
    check_pipeline_steps(h)
    check_pipeline_writes(h)
    check_first_start(h)


def check_first_start(h):
    """A first start: a config with nothing in it. The pages say what is missing and where it is set, and show no
    example as if it were a value."""
    area = "pipeline"
    other = second_harness(h, "first-start", "", listening=False)
    try:
        for size in ("desktop", "phone"):
            with other.context("light", size) as (ctx, watch):
                page = ctx.new_page()
                page.goto(other.base + "/pipeline")
                said = page.get_by_role("heading", name="No steps yet")
                said.wait_for()
                none = page.locator(".ui-sources-none")
                h.check(
                    area, f"first start {size}: the page says that no source is set and links to where one is",
                    none.count() == 1 and "No source is set" in none.inner_text() and none.locator("a").get_attribute("href") == "/settings#set-sources",
                )
                add = page.get_by_role("button", name="Add step").first
                at, under = add.bounding_box(), said.bounding_box()
                h.check(
                    area, f"first start {size}: Add step stands under its sentence at the same edge, and is the one filled button",
                    at["y"] > under["y"] and abs(at["x"] - under["x"]) <= 2 and "btn-primary" in (add.get_attribute("class") or "") and page.locator("main .btn-primary:visible").count() == 1,
                    f"button {at}, heading {under}",
                )
                h.audit(area, page, watch, f"first start {size}", size == "phone")
                h.shot(page, f"first-start-pipeline-light-{size}")
                none.locator("a").click()
                page.wait_for_selector("#set-sources .ui-set-live")
                # The link names one group of settings, and the page is there when it is drawn: its heading has focus.
                at_sources = poll(lambda: page.evaluate("document.activeElement && document.activeElement.id") == "set-sources-h", 5)
                top = page.evaluate("document.getElementById('set-sources').getBoundingClientRect().top")
                h.check(area, f"first start {size}: the link lands on the Sources group, not on the top of Settings", at_sources and 0 <= top < page.viewport_size["height"] * 0.6, f"focus on the heading {at_sources}, the group's top at {top:.0f}px")
                # From another page, so the whole of Settings loads with the group in its address (from Settings
                # itself only the fragment changes, and the browser jumps to a group that is already drawn).
                page.goto(other.base + "/pipeline")
                page.get_by_role("heading", name="No steps yet").wait_for()
                page.goto(other.base + "/settings#set-log")
                page.wait_for_selector("#set-log")
                log_top = "document.getElementById('set-log').getBoundingClientRect().top"
                landed = poll(lambda: 0 <= page.evaluate(log_top) < page.viewport_size["height"] * 0.6, 5)
                h.check(area, f"first start {size}: an address that names a group opens Settings at that group", landed, f"the Log group's top at {page.evaluate(log_top):.0f}px")
                page.goto(other.base + "/settings#set-sources")
                page.wait_for_selector("#set-sources .ui-set-live")
                host = page.locator('#set-sources .ui-field[data-key="Host"] input').first
                port = page.locator('#set-sources .ui-field[data-key="Port"] input').first
                h.check(area, f"first start {size}: the address and the port of a source that is not set are empty, not an example", host.input_value() == "" and port.input_value() == "", f"{host.input_value()!r} {port.input_value()!r}")
                lines = page.locator("#set-sources .ui-set-live").all_inner_texts()
                h.check(area, f"first start {size}: each source says that it is off and what turns it on", len(lines) == 2 and all(line.strip().startswith("Off. ") for line in lines), str(lines))
                h.shot(page, f"first-start-settings-light-{size}")
    finally:
        other.program.stop()


EMPTY_CONFIG = """ACARSProcessorSettings:
  ACARSHub:
    ACARS:
      Transport: udp-listen
      Host: 127.0.0.1
      Port: 5550 # swapped by check.py
"""


def check_pipeline_steps(h):
    """The steps editor, on a program with no steps at all: add a step, see the draft file, edit in Form and in YAML."""
    area = "pipeline"
    other = second_harness(h, "empty-pipeline", EMPTY_CONFIG)
    try:
        draft = other.program.folder / "config.draft.yaml"
        address = "http://127.0.0.1:9/hook"
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(other.base + "/pipeline")
            page.get_by_role("heading", name="No steps yet").wait_for()
            h.check(area, "with no step the page says so and offers Add step", page.get_by_role("button", name="Add step").count() >= 1)
            h.check(area, "nothing is written before a change", not draft.exists())
            page.get_by_role("button", name="Add step").first.click()
            dialog = page.get_by_role("dialog")
            dialog.wait_for()
            h.check(area, "the picker lists the modules by their labels, grouped by kind", dialog.get_by_role("button", name=re.compile(r"^Webhook\b")).count() == 1 and dialog.get_by_role("heading", name="Send", exact=True).count() == 1)
            dialog.get_by_label("Filter steps").fill("webh")
            visible = [t for t in dialog.locator("button.ui-pick:visible").all_inner_texts()]
            h.check(area, "the picker's filter narrows the list to what matches", len(visible) >= 1 and all("webh" in t.lower() for t in visible) and any(t.startswith("Webhook") for t in visible), str(visible))
            dialog.get_by_role("button", name=re.compile(r"^Webhook\b")).click()
            page.locator(".ui-editor h2", has_text="Webhook").wait_for()
            deadline = time.time() + 6
            while time.time() < deadline and not draft.exists():
                time.sleep(0.1)
            text = read_settled(draft)
            h.check(area, "adding a Webhook step writes config.draft.yaml", draft.exists() and "Webhook" in text and "Send" in text, text)
            h.check(area, "the list shows the new step as New, with no counts", page.locator(".ui-step .ui-changed", has_text="New").count() == 1 and page.locator(".ui-step-counts").count() == 0)
            box = page.get_by_label("Webhook address", exact=True)
            box.fill(address)
            # The address is a secret: it goes out once, when the box is left, and never as part of it is typed.
            box.blur()
            h.check(area, "a typed address reaches the draft file by itself", file_has(draft, address))
            page.get_by_label("Payload template").click()
            h.check(area, "a new step has no running value, so no field offers Revert", page.locator(".ui-running").count() == 0)
            # The YAML view: the step as the program holds it, and a misspelt option answered with the program's lines.
            page.get_by_role("radio", name="YAML").check()
            box = page.get_by_label("Step YAML")
            box.wait_for()
            h.check(area, "the YAML view shows the step as the program holds it, a stored address as !kept", "Webhook" in box.input_value() and "!kept" in box.input_value() and address not in box.input_value(), box.input_value())
            box.fill("Send:\n  Webhook:\n    URLL: " + address + "\n")
            box.blur()
            banner = page.locator(".p-banner .notice")
            field_error = page.locator(".ui-yaml .field-error")
            deadline = time.time() + 6
            while time.time() < deadline and not (banner.count() or field_error.count()):
                time.sleep(0.2)
            said = (banner.first.inner_text() if banner.count() else "") + " | " + (field_error.first.inner_text() if field_error.count() else "")
            # The program takes a misspelt option and says so in its check lines; the page shows those lines as they are.
            h.check(area, "a misspelt option in the YAML view shows the program's own check lines", banner.count() == 1 and "URLL" in banner.first.inner_text() and "ignored" in banner.first.inner_text(), said)
            h.shot(page, "pipeline-check-lines")
            box.fill("Send:\n  Webhook:\n    URL: " + address + "\n    Method: PUT\n")
            box.blur()
            page.locator(".p-banner .notice").wait_for(state="detached", timeout=6000)
            h.check(area, "saving the corrected step takes the banner away", True)
            page.get_by_role("radio", name="Form").check()
            method = page.get_by_label("Method", exact=True)
            method.wait_for()
            h.check(area, "back in Form, the corrected option shows in its box", method.input_value() == "PUT", method.input_value())
        # The form in every theme and size, with the step in the draft; no option name may show outside the YAML view.
        with other.visit(area, "/pipeline", "pipeline-draft") as opened:
            for o in opened:
                if o.phone:
                    o.page.locator(".ui-step-btn").first.click()
                o.page.locator(".ui-editor h2").wait_for()
                o.audit()
                o.check("the step's title is its module's label", o.page.locator(".ui-editor h2").inner_text() == "Webhook")
                o.check("Move up and Move down are buttons with words, and say why they are off", o.page.get_by_role("button", name="Move up").is_disabled() and o.page.get_by_text("Only step").count() == 1)
                o.check("Delete step is a button", o.page.get_by_role("button", name="Delete step").count() == 1)
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(other.base + "/pipeline")
            page.get_by_role("button", name="Delete step").click()
            page.get_by_role("heading", name="No steps yet").wait_for()
            poll(lambda: other.api(ctx, "/api/config")[0] == 200 and not draft_changes(other, ctx))
            status, body = other.api(ctx, "/api/config")
            # The program keeps the draft file with an empty step list; what matters here is that it lists no change.
            h.check(area, "deleting the only step, which the running config never had, leaves a draft with no change", status == 200 and not (body["draft"] or {}).get("changes"), str(body["draft"] and body["draft"].get("changes")))
    finally:
        other.program.stop()
    # A draft file the program cannot decode: the draft banner with the program's lines, and no step made up from it.
    broken = second_harness(h, "broken-draft", EMPTY_CONFIG, files={"config.draft.yaml": EMPTY_CONFIG + "Steps: [\n"})
    try:
        with broken.visit(area, "/pipeline", "pipeline-draftunparsed", themes=["light", "dark"], sizes=("desktop", "phone")) as opened:
            for o in opened:
                banner = o.page.locator(".p-banner .notice")
                banner.wait_for()
                text = banner.inner_text()
                o.check("an undecodable draft shows the draft banner with the program's lines", "The draft does not load" in text and "error:" in text, text)
                o.audit()
    finally:
        broken.program.stop()



# ---------- The draft bar: Review, Apply, Restore, and a config folder that cannot be written ----------


def make_read_only(folder):
    """Makes a config folder one this user cannot write in, and returns the function that undoes it. A POSIX folder is
    made 555; on Windows a deny entry for the user does it. A machine that cannot (root, say) raises, so the check
    says so rather than passing on a writable folder."""
    folder = Path(folder)
    if os.name == "nt":
        # The user's SID, not a name that may be empty or another account's: the second field of `whoami /user /fo csv`.
        who = subprocess.run(["whoami", "/user", "/fo", "csv", "/nh"], capture_output=True, text=True)
        fields = who.stdout.strip().split(",")
        if who.returncode != 0 or len(fields) < 2:
            raise RuntimeError("could not read the user's SID: " + (who.stderr.strip() or who.stdout.strip()))
        user = "*" + fields[1].strip('"')
        deny = subprocess.run(["icacls", str(folder), "/deny", f"{user}:(OI)(CI)(WD,AD)"], capture_output=True, text=True)
        if deny.returncode != 0:
            raise RuntimeError("icacls could not make the folder read-only: " + (deny.stderr.strip() or deny.stdout.strip()))

        def undo():
            back = subprocess.run(["icacls", str(folder), "/remove:d", user], capture_output=True, text=True)
            if back.returncode != 0:
                print(f"warning: the folder {folder} is still read-only for this user: {back.stderr.strip() or back.stdout.strip()}", file=sys.stderr)
    else:
        mode = folder.stat().st_mode
        folder.chmod(0o555)

        def undo():
            try:
                folder.chmod(mode)
            except OSError as err:
                print(f"warning: the folder {folder} is still read-only: {err}", file=sys.stderr)
    try:
        (folder / ".probe").write_text("x")
    except OSError:
        return undo
    (folder / ".probe").unlink()
    undo()
    raise RuntimeError("this machine cannot make a folder read-only for its own user")


STAGE_WORDS = ["Checking draft", "Keeping previous", "Replacing config", "Restarting"]
# Scrolls to the foot of the page, focuses the last control in the main part and says where its bottom edge is next to the
# top edge of the bar: [control bottom, bar top, number of controls].
FOCUS_LAST_JS = r"""
(sel) => {
  window.scrollTo(0, document.documentElement.scrollHeight);
  const items = [...document.querySelectorAll('#main a[href], #main button:not([disabled]), #main input:not([disabled]), #main textarea, #main select, #main summary')]
    .filter((e) => e.getClientRects().length && getComputedStyle(e).visibility !== 'hidden');
  const last = items[items.length - 1];
  if (!last) return null;
  last.focus();
  const r = last.getBoundingClientRect();
  const b = document.querySelector(sel).getBoundingClientRect();
  return [Math.round(r.bottom), Math.round(b.top), items.length];
}
"""

# Records the program's own "apply" events as the page receives them: the state, the stage and the stage's name. The
# stages are read from these, not from what the bar happened to draw between two frames, so a stage that passes quickly
# is still seen.
WATCH_STAGES_JS = r"""
() => {
  window.__stages = [];
  const add = EventSource.prototype.addEventListener;
  EventSource.prototype.addEventListener = function (type, fn, ...rest) {
    if (type === "apply") {
      add.call(this, type, (e) => {
        try {
          const j = JSON.parse(e.data).apply;
          window.__stages.push([j.state, j.stage, (j.stages || [])[j.stage - 1] || ""]);
        } catch (err) { /* a broken line is not an event */ }
      });
    }
    return add.call(this, type, fn, ...rest);
  };
}
"""


def check_apply(h):
    """The draft bar on the Pipeline page, with the keyboard: add a step, Review shows the check lines, Apply walks the
    four stages and ends Applied, Restore brings the earlier config back, a file changed outside is loaded, and a
    read-only config folder turns the editor off with its reason. The bar and the dialog are audited in both themes
    and both sizes."""
    area = "apply"
    other = second_harness(h, "apply-flow", EMPTY_CONFIG)
    folder = other.program.folder
    config, previous, draft = folder / "config.yaml", folder / "config.previous.yaml", folder / "config.draft.yaml"
    original = config.read_text(encoding="utf-8")
    address = "http://127.0.0.1:9/hook"
    bar = '.ui-draftbar[data-form="desktop"]'
    try:
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            page.add_init_script("(" + WATCH_STAGES_JS.strip() + ")()")
            page.goto(other.base + "/pipeline")
            page.get_by_role("heading", name="No steps yet").wait_for()
            page.locator(bar + " .ui-draftbar-status").wait_for()
            h.check(area, "with no draft the bar says since when the program runs, and offers nothing to apply", "Running since" in page.locator(bar).inner_text() and page.locator(bar + " .btn").count() == 0, page.locator(bar).inner_text())
            page.get_by_role("button", name="Add step").first.click()
            page.get_by_role("dialog").get_by_role("button", name=re.compile(r"^Webhook\b")).click()
            box = page.get_by_label("Webhook address", exact=True)
            box.fill(address)
            box.blur()  # the address goes out once, when the box is left
            page.locator(bar + '[data-state="draft"]').wait_for()
            # The address is written a moment after the box is left; Review is opened on the draft that holds it, so the bar
            # is not drawn again under the dialog.
            h.check(area, "the typed address reaches the draft file", file_has(draft, "127.0.0.1:9", 10))
            until(page, "document.querySelector('.ui-draftbar[data-form=desktop]').innerText.includes('written')", 5000)
            text = page.locator(bar).inner_text()
            h.check(area, "a draft shows its count of changes, its file and when it was written", "Draft \u00b7 1 change" in text and "config.draft.yaml" in text and "written" in text and "UTC" in text, text)
            primaries = page.locator(bar + " .btn-primary")
            h.check(area, "the bar has one primary action, Apply draft", primaries.count() == 1 and primaries.first.inner_text() == "Apply draft", str(primaries.all_inner_texts()))

            # Review, by keyboard: Enter opens it with focus inside, Escape closes it and gives focus back.
            review = page.locator(bar + " .ui-review-btn")
            review.focus()
            page.keyboard.press("Enter")
            dialog = page.locator("dialog.ui-review")
            dialog.wait_for()
            inside = lambda: page.evaluate("!!document.activeElement.closest('dialog')")
            h.check(area, "Review opens as a dialog with focus moved into it", inside())
            body = dialog.inner_text()
            h.check(area, "Review heads its list with the check's verdict and the program's own lines", "Check passed" in body and "can be used" in body and body.index("Check passed") < body.index("Step added"), body)
            h.check(area, "each change has its label in words, Running None for an added step, and Revert", "Step added" in body and re.search(r"Running\s+None", body) is not None and dialog.get_by_role("button", name="Revert").count() == 1, body)
            # Tab goes once through every stop of the dialog and wraps to its first: the number of presses is the number of stops + 1.
            stops = page.evaluate("""() => {
                const d = document.querySelector('dialog.ui-review');
                const s = [...d.querySelectorAll('button:not([disabled]), a[href], input:not([disabled]), select, textarea, summary, [tabindex]:not([tabindex="-1"])')].filter((e) => e.getClientRects().length);
                window.__stops = s;
                return s.length;
            }""")
            path = []
            for _ in range(stops + 1):
                page.keyboard.press("Tab")
                path.append(page.evaluate("window.__stops.indexOf(document.activeElement)"))
            # The press after the last stop leaves the dialog for the browser itself (nothing of the page behind takes it); one more is the first stop again.
            behind = page.evaluate("!!document.activeElement.closest('#main, .a-top, .ui-draftbar') && !document.activeElement.closest('dialog')")
            page.keyboard.press("Tab")
            again = page.evaluate("window.__stops.indexOf(document.activeElement)")
            h.check(area, "Tab goes through the dialog's stops (%d), then leaves the last one for the browser and not for the page behind, and comes back to the first" % stops, stops > 1 and path[:stops] == list(range(stops)) and path[stops] in (0, -1) and not behind and again == (1 if path[stops] == 0 else 0), str([path, behind, again]))
            page.keyboard.press("Escape")
            dialog.wait_for(state="detached")
            returned = page.evaluate("document.activeElement.classList.contains('ui-review-btn')")
            h.check(area, "Escape closes Review and returns focus to Review changes", returned)

            # Apply, by keyboard: the next control after Review changes is Apply draft.
            page.keyboard.press("Tab")
            focused = page.evaluate("document.activeElement.textContent")
            h.check(area, "Tab from Review changes reaches Apply draft", focused == "Apply draft", focused)
            page.keyboard.press("Enter")
            page.locator(bar + '[data-state="applied"]').wait_for(timeout=40000)
            events = page.evaluate("window.__stages")
            seen = [e[1] for e in events]
            names = {e[1]: e[2] for e in events}
            h.check(area, "Apply walks the four stages in order, named, and ends done",
                    seen == sorted(seen) and set(seen) == {1, 2, 3, 4} and [names.get(n) for n in (1, 2, 3, 4)] == STAGE_WORDS and events[-1][0] == "done", str(events))
            shown = page.locator(bar).inner_text()
            h.check(area, "the bar says Applied 1 change with the time it has run since, and offers Restore previous", re.search(r"Applied 1 change\. Running since\s+\S+ UTC", shown) is not None and page.get_by_role("button", name="Restore previous").count() >= 1, shown)
            h.check(area, "focus is on the bar when the job ends, not lost", until(page, "document.activeElement.classList.contains('ui-draftbar')", 3000))
            h.check(area, "the new config is on disk, and the old one is kept as config.previous.yaml", "Webhook" in read_settled(config) and previous.exists() and read_settled(previous) == original and not draft.exists())
            h.shot(page, "apply-applied")

            # Restore previous brings the earlier config back.
            page.get_by_role("button", name="Restore previous").first.click()
            page.get_by_text("Restored the previous config").first.wait_for(timeout=40000)
            h.check(area, "Restore previous brings the earlier config back", read_settled(config) == original)
            page.get_by_role("heading", name="No steps yet").wait_for(timeout=10000)
            h.check(area, "after Restore the Pipeline page shows the earlier steps (none): no step row is left", page.locator(".ui-step").count() == 0, str(page.locator(".ui-step").count()))

            # A file changed outside the interface, with no draft: the bar says so and offers to load it, and only that.
            edited = original + "\n# edited outside the interface\n"
            config.write_text(edited, encoding="utf-8")
            page.reload()
            page.get_by_text("was changed outside the interface").first.wait_for(timeout=15000)
            h.check(area, "a config.yaml changed outside the interface is named, with Load the file on disk and no Apply", page.get_by_role("button", name="Load the file on disk").count() >= 1 and page.locator(bar).get_by_role("button", name=re.compile("^Apply")).count() == 0, page.locator(bar).inner_text())
            kept = read_settled(previous)
            page.get_by_role("button", name="Load the file on disk").first.click()
            page.get_by_text("Loaded config.yaml").first.wait_for(timeout=40000)
            h.check(area, "Load the file on disk runs the file as it is: the file is as the outside edit left it, nothing else was written",
                    read_settled(config) == edited and not draft.exists() and read_settled(previous) == kept, str(read_settled(config)[-60:]))

            # The same with a draft: Load the file on disk and Apply anyway, never a plain Apply.
            running = ctx.request.get(other.base + "/api/config").json()["running"]["rev"]
            made = ctx.request.post(other.base + "/api/draft/ops", data={"rev": running, "ops": [{"op": "insertStep", "index": 0, "step": {"Send": {"Webhook": {"URL": address}}}}]})
            h.check(area, "a draft can be made through the API beside a changed file", made.status == 200, str(made.status))
            config.write_text(edited + "# edited again\n", encoding="utf-8")
            page.reload()
            page.get_by_text("was changed outside the interface").first.wait_for(timeout=15000)
            shown = [page.locator(bar).get_by_role("button", name=name).count() for name in ("Load the file on disk", "Apply anyway", "Apply draft")]
            h.check(area, "with a draft the changed file offers Load the file on disk and Apply anyway, and not a plain Apply draft", shown[0] >= 1 and shown[1] >= 1 and shown[2] == 0, str(shown))
            page.get_by_role("button", name="Load the file on disk").first.click()
            page.get_by_text("Loaded config.yaml").first.wait_for(timeout=40000)
            h.check(area, "Load the file on disk leaves the draft as it was and runs the file as it is", draft.exists() and read_settled(config).endswith("# edited again\n"))
            cfg_now = ctx.request.get(other.base + "/api/config").json()
            gone = ctx.request.delete(other.base + "/api/draft", headers={"If-Match": cfg_now["draft"]["rev"]}, data={})
            h.check(area, "the draft is discarded again for the checks that follow", gone.status in (200, 204) and not draft.exists(), str(gone.status))

        # The bar and the dialog in every theme and size, with a draft made through the API.
        with other.context() as (ctx, watch):
            cfg = ctx.request.get(other.base + "/api/config").json()
            answer = ctx.request.post(other.base + "/api/draft/ops", data={"rev": cfg["running"]["rev"], "ops": [{"op": "insertStep", "index": 0, "step": {"Send": {"Webhook": {"URL": address}}}}]})
            made = answer.status == 200
            h.check(area, "a draft can be made through the API for the audits", made, str(answer.status))
        # The blocks that follow work on that draft, in this order; without it they would only wait and time out.
        with (other.visit(area, "/pipeline", "apply-draft") if made else nullcontext([])) as opened:
            for o in opened:
                form = "phone" if o.phone else "desktop"
                visible = o.page.locator(f'.ui-draftbar[data-form="{form}"][data-state="draft"]')
                visible.wait_for()
                o.audit()
                o.check("the bar shows the draft and one primary action", "Draft \u00b7 1 change" in visible.inner_text() and visible.locator(".btn-primary").count() == 1, visible.inner_text())
                if not o.phone:
                    fit = o.page.evaluate("(sel) => [parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--ui-bottom-h')), document.querySelector(sel).offsetHeight]", bar)
                    o.check("the page keeps room for the bar, so a focused control is never under it", abs(fit[0] - fit[1]) <= 1 and fit[1] > 0, str(fit))
                # The last control of the page, focused at the foot of the page, is not under the bar.
                foot = o.page.evaluate(FOCUS_LAST_JS, ".ui-phonebar" if o.phone else bar)
                o.check("the last control of the page, focused at its foot, is not covered by the bar", foot is not None and foot[0] <= foot[1] + 1, str(foot))
                opener = visible.locator(".ui-draftbar-open") if o.phone else visible.locator(".ui-review-btn")
                opener.click()
                o.page.locator("dialog.ui-review").wait_for()
                o.audit("-review")
                o.page.keyboard.press("Escape")
                o.page.locator("dialog.ui-review").wait_for(state="detached")
        # The bar and the dialog where the page is narrow: 320 px, and 200% zoom (640 px wide at the same device size).
        for width in ((320, 640) if made else ()):
            with other.context(size=(width, 700)) as (ctx, watch):
                page = ctx.new_page()
                page.goto(other.base + "/pipeline")
                form = page.locator('.ui-draftbar[data-form="phone"][data-state="draft"]')
                if not need(h, area, f"at {width} px the draft row is drawn", form):
                    continue
                over = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
                h.check(area, f"at {width} px the bar causes no sideways scrolling", over <= 1, f"{over}px")
                clipped = page.evaluate("(sel) => [...document.querySelectorAll(sel + ' .btn, ' + sel + ' a')].filter((e) => e.getClientRects().length).map((e) => e.getBoundingClientRect()).filter((r) => r.left < -0.5 || r.right > window.innerWidth + 0.5).length", ".ui-draftbar[data-form=phone]")
                h.check(area, f"at {width} px no control of the bar is clipped", clipped == 0, str(clipped))
                form.locator(".ui-draftbar-open").click()
                page.locator("dialog.ui-review").wait_for()
                box = page.evaluate("(() => { const r = document.querySelector('dialog.ui-review').getBoundingClientRect(); return [r.left, r.right, window.innerWidth, document.documentElement.scrollWidth]; })()")
                h.check(area, f"at {width} px the Review dialog fits the screen", box[0] >= -0.5 and box[1] <= box[2] + 0.5 and box[3] <= box[2] + 1, str(box))
                page.keyboard.press("Escape")

        # Discard asks first, with the way back first, and takes the draft away.
        with (other.context() if made else nullcontext((None, None))) as (ctx, watch):
            if made:
                page = ctx.new_page()
                page.goto(other.base + "/pipeline")
                page.locator(bar + " .ui-review-btn").click()
                page.get_by_role("button", name="Discard draft").first.click()
                confirm = page.locator("dialog.ui-dialog:not(.ui-review)")
                confirm.wait_for()
                h.check(area, "Discard draft asks first, naming the changes and the file", "1 change" in confirm.inner_text() and "config.draft.yaml" in confirm.inner_text(), confirm.inner_text())
                h.check(area, "the confirmation lists Keep draft before Discard draft", confirm.get_by_role("button").all_inner_texts() == ["Keep draft", "Discard draft"], str(confirm.get_by_role("button").all_inner_texts()))
                confirm.get_by_role("button", name="Keep draft").click()
                confirm.wait_for(state="detached")
                h.check(area, "Keep draft leaves the draft and Review as they were", draft.exists() and page.locator("dialog.ui-review").count() == 1)
                page.get_by_role("button", name="Discard draft").first.click()
                confirm.wait_for()
                confirm.get_by_role("button", name="Discard draft").click()
                page.locator('.ui-draftbar[data-form="desktop"]:not([data-state="draft"])').wait_for()
                deadline = time.time() + 5
                while time.time() < deadline and draft.exists():
                    time.sleep(0.1)
                # The last job (the file loaded above) is still the program's last word until the next draft is written.
                h.check(area, "confirming takes the draft file away and the bar no longer shows a draft", not draft.exists() and "Draft" not in page.locator(bar).inner_text(), page.locator(bar).inner_text())

        # Revert, with two changes in the draft: the dialog opens again with focus on a Revert button; with none left, focus is not lost.
        with other.context() as (ctx, watch):
            running = ctx.request.get(other.base + "/api/config").json()["running"]["rev"]
            ops = [{"op": "insertStep", "index": 0, "step": {"Send": {"Webhook": {"URL": address}}}}, {"op": "insertStep", "index": 0, "step": {"Send": {"Webhook": {"URL": address + "2"}}}}]
            two = ctx.request.post(other.base + "/api/draft/ops", data={"rev": running, "ops": ops})
            h.check(area, "a draft of two changes can be made through the API", two.status == 200, str(two.status))
            if two.status == 200:
                page = ctx.new_page()
                page.goto(other.base + "/pipeline")
                page.locator(bar + " .ui-review-btn").click()
                dialog = page.locator("dialog.ui-review")
                dialog.wait_for()
                dialog.get_by_role("button", name="Revert").first.click()
                # The dialog is drawn again with the rest: one Revert left, and focus on it.
                again = until(page, "document.querySelectorAll('dialog.ui-review[open] .ui-change-list button').length === 1 && !!document.activeElement.closest('dialog.ui-review') && document.activeElement.textContent.includes('Revert')", 8000)
                h.check(area, "after Revert the dialog shows the rest, with focus on the next Revert", again, dialog.inner_text())
                dialog.get_by_role("button", name="Revert").first.click()
                kept = until(page, "!document.querySelector('dialog.ui-review[open]') && (document.activeElement.classList.contains('ui-review-btn') || document.activeElement.classList.contains('ui-draftbar'))", 5000)
                h.check(area, "after the last Revert focus is on the Review changes button or the bar", kept, page.evaluate("document.activeElement.tagName + ' ' + document.activeElement.className"))

        # Another tab applies a draft while this page is open (no text of this page's own is waiting to be sent): the page
        # reads the config again and draws it, with focus kept in the list and the same step selected.
        with other.context() as (ctx, watch):
            def draft_through_api(index, url, step=None):
                state = ctx.request.get(other.base + "/api/config").json()
                rev = state["draft"]["rev"] if state.get("draft") else state["running"]["rev"]
                made = ctx.request.post(other.base + "/api/draft/ops", data={"rev": rev, "ops": [{"op": "insertStep", "index": index, "step": step or {"Send": {"Webhook": {"URL": url}}}}]})
                return ctx.request.get(other.base + "/api/config").json()["draft"]["rev"] if made.status == 200 else None

            def apply_through_api(rev):
                return ctx.request.post(other.base + "/api/apply", data={"rev": rev}).status

            rev = draft_through_api(0, address)
            page = ctx.new_page()
            page.goto(other.base + "/pipeline")
            page.locator(bar + '[data-state="draft"]').wait_for()
            status = apply_through_api(rev) if rev else 0
            h.check(area, "an Apply made through the API (another tab) is accepted", status in (200, 202), str(status))
            page.locator(bar + '[data-state="applied"]').wait_for(timeout=40000)
            # The bar says it before the page has read the new config.
            h.check(area, "a page that did not make the Apply draws the new steps without a reload", until(page, "document.querySelectorAll('.ui-step').length === 1", 8000), str(page.locator(".ui-step").count()))
            page.locator(".ui-step-btn").first.focus()
            rev = draft_through_api(1, address + "3")
            page.locator(bar + '[data-state="draft"]').wait_for()
            status = apply_through_api(rev) if rev else 0
            page.locator(bar + '[data-state="applied"]').wait_for(timeout=40000)
            until(page, "document.querySelectorAll('.ui-step').length === 2", 8000)
            kept = page.evaluate("[document.querySelectorAll('.ui-step').length, !!document.activeElement.closest('.ui-steps')]")
            h.check(area, "after another tab's Apply the list is drawn again and focus is still in it", status in (200, 202) and kept == [2, True], str(kept))

            # A typed value that is not valid is held (a number step's box typed with letters). The page's own Restore from the
            # bar drops it: the editor shows the restored steps, with no notice about typing.
            filter_step = {"Filter": {"Builtin": {"MinTextLength": 20}}}
            wanted = page.locator(".ui-step").count()

            def apply_filter_step():
                before = ctx.request.get(other.base + "/api/config").json()["running"]["rev"]
                rev = draft_through_api(0, address, filter_step)
                page.locator(bar + '[data-state="draft"]').wait_for()
                answered = apply_through_api(rev) if rev else 0
                # The page shows the draft's steps at once, so the job's end is read from the program: the running config changed.
                deadline = time.time() + 40
                while time.time() < deadline and ctx.request.get(other.base + "/api/config").json()["running"]["rev"] == before:
                    time.sleep(0.3)
                return answered

            def hold_a_value():
                page.locator(".ui-step-btn").first.click()
                box = page.get_by_label("Text at least (characters)", exact=True)
                box.wait_for()
                original_text = box.input_value()
                box.fill("abc")
                box.blur()
                return box, original_text, appears(page.locator(".ui-editor .field-error"), 6000)

            status = apply_filter_step()
            until(page, "document.querySelectorAll('.ui-step').length === %d" % (wanted + 1), 40000)
            box, _, held_shown = hold_a_value()
            h.check(area, "a typed value that is not valid is held and marked", status in (200, 202) and held_shown, str(status))
            page.get_by_role("button", name="Restore previous").first.click()
            page.get_by_text("Restored the previous config").first.wait_for(timeout=40000)
            until(page, "document.querySelectorAll('.ui-step').length === %d" % wanted, 8000)
            h.check(area, "Restore from the bar with a value held: the editor shows the restored steps, no notice blames typing, and the held text is gone",
                    page.locator(".ui-step").count() == wanted and page.locator(".p-notes .notice").count() == 0
                    and page.get_by_label("Text at least (characters)", exact=True).count() == 0, page.locator(".p-notes").inner_text())

            # Another tab applies while a value is held (in a step the running config has): the notice shows, with one action;
            # clearing the value draws the editor again from the new config.
            status = apply_filter_step()
            until(page, "document.querySelectorAll('.ui-step').length === %d" % (wanted + 1), 40000)
            rev = draft_through_api(wanted + 1, address + "4")
            h.check(area, "a second draft can be made through the API for the held value", bool(rev), "apply %s, steps %d, bar %s" % (status, page.locator(".ui-step").count(), page.locator(bar).inner_text()))
            if rev:
                page.locator(bar + '[data-state="draft"]').wait_for()
                until(page, "document.querySelectorAll('.ui-step').length === %d" % (wanted + 2), 8000)
                box, original_text, held_shown = hold_a_value()
                status = apply_through_api(rev) if rev and held_shown else 0
                page.locator(bar + '[data-state="applied"]').wait_for(timeout=40000)
                note = page.locator(".p-notes .notice")
                h.check(area, "another tab's Apply with a value held: the page says so and offers Load the new config, not 'open this page again'",
                        status in (200, 202) and appears(note, 8000) and "while you were typing" in note.first.inner_text() and page.locator(".p-notes").get_by_role("button", name="Load the new config").count() == 1 and "Open this page again" not in note.first.inner_text(), note.first.inner_text() if note.count() else "")
                h.check(area, "the held value is still in its box, marked, while the notice shows", until(page, "document.querySelectorAll('.ui-editor').length === 1 && !!document.querySelector('.ui-editor input[aria-invalid=true]')", 5000))
                box.fill(original_text)
                box.blur()
                # The value was made in an editor drawn before the other tab's Apply: it is not sent (its step may be another
                # step now), the page says so, and the editor is drawn from the new config.
                said = appears(in_main(page, "The running config changed, so this was not saved: Text at least (characters) in step 1 (%s)." % original_text), 8000)
                until(page, "document.querySelectorAll('.ui-step').length === %d" % (wanted + 2), 6000)
                h.check(area, "clearing the held value after another tab's Apply is not sent: the page says the running config changed and draws the editor from the new config",
                        said and page.get_by_label("Text at least (characters)", exact=True).input_value() == original_text and page.locator(".ui-step").count() == wanted + 2,
                        page.locator(".p-notes").inner_text() + " | " + str(page.locator(".ui-step").count()))

                # The same, and the held value is corrected to another valid one: it is queued before the editor is drawn
                # again, so the draft gets it and the box shows what was typed.
                rev = draft_through_api(wanted + 2, address + "6")
                page.locator(bar + '[data-state="draft"]').wait_for()
                until(page, "document.querySelectorAll('.ui-step').length === %d" % (wanted + 3), 8000)
                box, original_text, held_shown = hold_a_value()
                status = apply_through_api(rev) if rev and held_shown else 0
                page.locator(bar + '[data-state="applied"]').wait_for(timeout=40000)
                told = appears(page.locator(".p-notes .notice"), 8000)
                # The sentence of the value before this one is still there, so it does not tell that the page has read the
                # new config: the step that was new in the draft is in the list then, and is not new.
                told = until(page, "((all) => all.length === %d && !all.some((s) => /\\bNew\\b/.test(s.textContent)))([...document.querySelectorAll('.ui-step')])" % (wanted + 3), 8000) and told
                typed = str(int(original_text or "0") + 3)
                # What the box shows at the moment its value is sent: the final state is the same either way, so this is
                # what tells a value queued first from an editor drawn again first.
                page.evaluate("""() => {
                    const send = window.fetch;
                    window.__boxAtSend = [];
                    window.fetch = function (url) {
                        if (String(url).includes('/api/draft/ops')) {
                            const label = [...document.querySelectorAll('.ui-editor label')].find((l) => l.textContent.trim() === 'Text at least (characters)');
                            const box = label && document.getElementById(label.htmlFor);
                            window.__boxAtSend.push(box ? box.value : null);
                        }
                        return send.apply(this, arguments);
                    };
                }""")
                box.fill(typed)
                box.blur()
                said = appears(in_main(page, "Text at least (characters) in step 1 (%s)." % typed), 8000)
                at_send = page.evaluate("window.__boxAtSend")
                h.check(area, "a value corrected after another tab's Apply is not sent at all: it was made under the config that was running before", at_send == [], str(at_send))
                written = poll(lambda: ('"MinTextLength": %s' % typed) in json.dumps((ctx.request.get(other.base + "/api/config").json().get("draft") or {}).get("file", {})), 3)
                h.check(area, "and it is in no draft, the page says so, and the editor shows the new config",
                        status in (200, 202) and told and said and not written and page.get_by_label("Text at least (characters)", exact=True).input_value() == original_text,
                        "apply %s, notice %s, said %s, written %s, box %s" % (status, told, said, written, page.get_by_label("Text at least (characters)", exact=True).input_value()))

                # Focus in a field stays there when another tab's draft arrives.
                page.get_by_label("Text at least (characters)", exact=True).focus()
                setting = "document.activeElement.closest('[data-path]') ? document.activeElement.closest('[data-path]').getAttribute('data-path') : ''"
                focused = page.evaluate(setting)
                draft_through_api(1, address + "5")
                until(page, "document.querySelectorAll('.ui-step').length === %d" % (wanted + 4), 8000)
                where = page.evaluate("[document.activeElement.tagName, !!document.activeElement.closest('.ui-editor')]")
                h.check(area, "a field keeps focus when another tab's draft arrives: it is not moved to the heading", where == ["INPUT", True] and bool(focused) and page.evaluate(setting) == focused, "%s, setting %s then %s" % (where, focused, page.evaluate(setting)))
    finally:
        other.program.stop()

    # A config folder that cannot be written: the editor is off, with the reason.
    locked = second_harness(h, "read-only", EMPTY_CONFIG)
    undo = None
    try:
        undo = make_read_only(locked.program.folder)
        with locked.context() as (ctx, watch):
            page = ctx.new_page()
            deadline = time.time() + 25
            off = False
            while time.time() < deadline and not off:
                page.goto(locked.base + "/pipeline")
                page.locator(bar).wait_for()
                until(page, "document.querySelector('.ui-draftbar[data-form=desktop]').innerText.trim().length > 0", 3000)
                off = "Editing is off" in page.locator(bar).inner_text()
                if not off:
                    time.sleep(2)  # the program looks at its folder again every few seconds
            text = page.locator(bar).inner_text()
            h.check(area, "with the config folder read-only the bar says editing is off, and why", off and "config folder cannot be written" in text, text)
            add = page.get_by_role("button", name="Add step")
            h.check(area, "and the editor cannot add a step: no Add step, or one that is off", add.count() == 0 or not add.first.is_enabled())
            h.check(area, "and the bar offers no Apply", page.locator(bar + " .btn").count() == 0)
            empty_text = page.locator("#main").inner_text()
            h.check(area, "and the empty state does not tell the person to add a step", "Without a step the program sends nothing." in empty_text and "Add a step" not in empty_text, empty_text)
        with locked.visit(area, "/pipeline", "apply-readonly") as opened:
            for o in opened:
                o.page.locator(".ui-draftbar-status:visible", has_text="Editing is off").wait_for()
                o.audit()
    finally:
        if undo:
            undo()
        locked.program.stop()
    check_under_hands(h)


def read_settled(path):
    """The text of a file the program may be replacing at this moment (Windows refuses a read then), or "" when there is none."""
    for _ in range(50):
        try:
            return path.read_text(encoding="utf-8") if path.exists() else ""
        except PermissionError:
            time.sleep(0.1)
    return ""


def file_has(path, needle, seconds=6):
    """True when the file holds the text within the time: the page writes a moment after the box is left."""
    deadline = time.time() + seconds
    while time.time() < deadline:
        try:
            if path.exists() and needle in path.read_text(encoding="utf-8"):
                return True
        except PermissionError:
            pass  # the program is replacing it at this moment
        time.sleep(0.1)
    return False


def add_step(page, label, index=None):
    """Adds a step through the picker (the one called label, or the index-th of the list) and waits until the list has one more."""
    before = page.locator(".ui-step-btn").count()
    # The button is at the top of the page. With a draft the docked bar covers the foot of the window and the top bar its
    # head, and a click that Playwright scrolls into view can land under either: start from the top.
    page.evaluate("window.scrollTo(0, 0)")
    page.get_by_role("button", name="Add step").first.click()
    dialog = page.get_by_role("dialog")
    dialog.wait_for()
    if index is None:
        dialog.get_by_role("button", name=re.compile(rf"^{re.escape(label)}\b")).first.click()
    else:
        dialog.locator("button.ui-pick").nth(index).click()
    deadline = time.time() + 8
    while time.time() < deadline and page.locator(".ui-step-btn").count() <= before:
        time.sleep(0.1)


# Three steps no message gets past, the last with a stored secret.
HANDS_CONFIG = EMPTY_CONFIG + """Steps:
  - Filter:
      Builtin:
        HasText: true
  - Filter:
      Builtin:
        MinTextLength: 1000
  - Send:
      Matrix:
        Homeserver: http://127.0.0.1:9
        AccessToken: MADE-UP-TOKEN-ONE
        RoomID: '!made-up:example.invalid'
"""

# A second stream beside the page's own, which counts what the program told this tab: what came is known without the
# page having drawn it.
HEARD_JS = """() => {
  window.__heard = { message: 0, draft: 0 };
  const stream = new EventSource('/api/events');
  for (const name of Object.keys(window.__heard)) stream.addEventListener(name, () => window.__heard[name]++);
  return new Promise((done) => stream.addEventListener('open', () => done(true)));
}"""


def check_under_hands(h):
    """What a person has in hand while the draft or the running config changes: a press on a row that is held down, a value
    typed again after one that was not saved, a changed address that waits for its secret, and an open message of the run
    before."""
    area = "apply"
    other = second_harness(h, "under-hands", HANDS_CONFIG)
    draft = other.program.folder / "config.draft.yaml"

    def hold(page, target):
        """Presses the mouse button on the target and keeps it down."""
        at = target.bounding_box() or target.bounding_box()  # None when the list was drawn again while it was measured
        page.mouse.move(at["x"] + at["width"] / 2, at["y"] + at["height"] / 2)
        page.mouse.down()

    def drawn(page):
        """Two frames later: whatever the page draws for what it heard is on the screen."""
        page.evaluate("() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))")

    try:
        with other.context() as (ctx, watch):
            # A message arrives between the press and the release: the row is still the one that was pressed.
            other.program.send_udp(acars_line(".N00021", "XX0021", "MADE UP FIRST"))
            wait_for_messages(other, 1)
            messages = ctx.new_page()
            messages.goto(other.base + "/messages")
            pressed = messages.locator(".m-table tbody tr", has_text="N00021").locator(".ui-rowbtn")
            pressed.wait_for()
            messages.evaluate(HEARD_JS)
            hold(messages, pressed)
            other.program.send_udp(acars_line(".N00022", "XX0022", "MADE UP SECOND"))
            heard = until(messages, "window.__heard.message >= 1", 15000)
            drawn(messages)
            messages.mouse.up()
            panel = messages.locator(".m-panel")
            h.check(area, "a press on a message opens it although another message arrives before the release", heard and appears(panel.locator("h2", has_text="N00021"), 5000), panel.inner_text()[:120] if panel.count() else "no message is open")
            h.check(area, "and the message that arrived is in the list after it", until(messages, "document.querySelectorAll('.m-table tbody tr[data-id]').length === 2", 5000))
            h.check(area, "a message of this run names its steps with links to them", panel.locator("a.ui-trace-name").count() == 3, panel.inner_text())

            page = ctx.new_page()
            page.goto(other.base + "/pipeline")
            page.locator(".ui-step-btn").nth(2).wait_for()
            page.evaluate(HEARD_JS)
            open_step(page, 1)
            box = page.get_by_label("Text at least (characters)", exact=True)
            # The program does not get a value; a newer one is typed and saved: the older one is not offered again.
            page.route("**/api/draft/ops", lambda route: route.abort("connectionrefused"))
            box.fill("1500")
            box.blur()
            again = page.get_by_role("button", name="Apply again")
            h.check(area, "a value the program did not get waits for Apply again", appears(again, 8000))
            page.unroute("**/api/draft/ops")
            box.fill("2000")
            box.blur()
            h.check(area, "a newer value is saved", file_has(draft, "MinTextLength: 2000"))
            gone = poll(lambda: again.count() == 0, 5)
            if not gone:
                again.first.click()
                file_has(draft, "MinTextLength: 1500")
            h.check(area, "and the older one cannot be put over it with Apply again", gone and "MinTextLength: 2000" in read_settled(draft), read_settled(draft)[-200:])

            # A step's YAML that is being typed stays in its box, with the cursor, when another tab changes another step.
            page.get_by_role("radio", name="YAML").check()
            text = page.get_by_label("Step YAML")
            text.wait_for()
            text.fill(text.input_value().replace("2000", "2100"))
            typed = text.input_value()
            text.evaluate("(box) => box.setSelectionRange(3, 5)")
            heard = page.evaluate("window.__heard.draft")
            made = draft_ops(other, ctx, [{"op": "set", "path": ["Steps", 0, "Filter", "Builtin", "Invert"], "value": False}])
            until(page, f"window.__heard.draft > {heard}", 8000)
            drawn(page)
            h.check(area, "a step's YAML that is being typed stays when another tab changes the draft, with the cursor where it was", made == 200 and text.input_value() == typed
                    and text.evaluate("(box) => document.activeElement === box && box.selectionStart === 3 && box.selectionEnd === 5"), f"{made} {text.input_value()!r}")
            text.blur()
            h.check(area, "and it is saved when the box is left", file_has(draft, "MinTextLength: 2100") and "Invert: false" in read_settled(draft), read_settled(draft)[-300:])
            # The program does not get a YAML, and the person goes on in the form: the text is kept, the bar leads to it, and
            # the saved text can be had back.
            page.route("**/api/draft/ops", lambda route: route.abort("connectionrefused"))
            text.fill(text.input_value().replace("2100", "2200"))
            text.blur()
            appears(again, 8000)
            page.unroute("**/api/draft/ops")
            page.get_by_role("radio", name="Form").check()
            box.fill("2050")
            box.blur()
            saved = file_has(draft, "MinTextLength: 2050")
            bar = page.locator(".ui-draftbar:visible")
            link = bar.locator("a.ui-problem-link", has_text="Step YAML")
            h.check(area, "a step's YAML that was not saved is kept through a change in the form: the bar lists it, and Apply is off", saved and appears(link, 5000)
                    and bar.get_by_role("button", name="Apply draft").is_disabled(), bar.inner_text())
            link.click()
            text.wait_for()
            said = page.locator(".ui-yaml .field-error").inner_text()
            h.check(area, "the text is in its box, which says that the step was changed since", "MinTextLength: 2200" in text.input_value() and "The step was changed after this was typed" in said, said)
            for theme in ("light", "dark"):
                page.emulate_media(color_scheme=theme)
                h.shot(page, f"pipeline-yaml-kept-{theme}")
            # Windows' high contrast mode takes the colours of the page away: the choice of Form or YAML still shows.
            page.emulate_media(color_scheme="light", forced_colors="active")
            looks = page.evaluate("[...document.querySelectorAll('.ui-editor-head .seg label')].map((l) => getComputedStyle(l).backgroundColor)")
            h.check(area, "in high contrast mode the chosen one of Form and YAML looks different", len(looks) == 2 and looks[0] != looks[1], looks)
            page.emulate_media(color_scheme="light", forced_colors="none")
            in_box = "document.activeElement === document.querySelector('.ui-yaml textarea')"
            done = lambda: poll(lambda: link.count() == 0 and bar.get_by_role("button", name="Apply draft").is_enabled(), 5)
            page.get_by_role("button", name="Go back to the saved text").click()
            back = until(page, "document.querySelector('.ui-yaml textarea').value.includes('2050')", 5000)
            h.check(area, "Go back to the saved text shows it with the cursor in its box, and Apply is on", back and done() and until(page, in_box, 5000), bar.inner_text())

            # The same once more, and now the kept text is the one that is wanted: it is saved as it is, by the keyboard.
            page.route("**/api/draft/ops", lambda route: route.abort("connectionrefused"))
            text.fill(text.input_value().replace("2050", "2250"))
            text.blur()
            appears(again, 8000)
            page.unroute("**/api/draft/ops")
            page.get_by_role("radio", name="Form").check()
            box.fill("2060")
            box.blur()
            passed = file_has(draft, "MinTextLength: 2060") and appears(link, 5000)
            link.click()
            page.get_by_role("button", name="Save this text").focus()
            page.keyboard.press("Enter")
            h.check(area, "Save this text puts the kept text in the draft, with the cursor in its box, and Apply is on", passed and file_has(draft, "MinTextLength: 2250") and done()
                    and until(page, in_box, 5000) and page.get_by_role("button", name="Save this text").count() == 0, bar.inner_text())
            page.get_by_role("radio", name="Form").check()
            box.wait_for()

            # The press that leaves the box saves its value, and the list is drawn again for the new draft: the step opens.
            before = page.evaluate("window.__heard.draft")
            box.fill("2500")
            hold(page, page.locator(".ui-step-btn").nth(0))
            saved = file_has(draft, "MinTextLength: 2500") and until(page, f"window.__heard.draft > {before}", 8000)
            drawn(page)
            page.mouse.up()
            h.check(area, "a press on a step opens it although the value that was left is saved before the release", saved and appears(page.locator(".ui-editor h2", has_text="Has text"), 5000), page.locator(".ui-editor h2").inner_text())

            # A changed address waits for its secret, and another tab applies the draft with a step put first.
            open_step(page, 2)
            server = page.get_by_label("Server address", exact=True)
            server.fill("http://127.0.0.1:10")
            server.blur()
            warn = page.locator(".ui-warn-line", has_text="Enter this again")
            h.check(area, "a changed address asks for its secret again", appears(warn, 6000))
            first = {"Filter": {"Builtin": {"MaxTextLength": 5000}}}
            rev = ctx.request.get(other.base + "/api/config").json()["draft"]["rev"]
            made = ctx.request.post(other.base + "/api/draft/ops", data={"rev": rev, "ops": [{"op": "insertStep", "index": 0, "step": first}]})
            rev = ctx.request.get(other.base + "/api/config").json()["draft"]["rev"]
            applied = ctx.request.post(other.base + "/api/apply", data={"rev": rev})
            h.check(area, "another tab puts a step first and applies", made.status == 200 and applied.status in (200, 202), f"{made.status} {applied.status}")
            note = page.locator(".p-notes .notice", has_text="was not saved")
            h.check(area, "after another tab's Apply the page says that the address was not saved", appears(note, 40000) and "Server address" in note.first.inner_text(), page.locator(".p-notes").inner_text())
            h.check(area, "and asks for no secret that would be saved beside the old address", poll(lambda: warn.count() == 0, 5) and not draft.exists(), f"{warn.count()} boxes ask")

            # The message of the run before stays open: the steps of the new list are not its steps.
            named = until(messages, "document.querySelectorAll('.m-panel .ui-trace-name').length === 3 && !document.querySelector('.m-panel a.ui-trace-name')", 15000)
            h.check(area, "a message of the run before names no step of the new list and links to none", named and "Text length at most" not in panel.inner_text(), panel.inner_text())
            other.program.send_udp(acars_line(".N00023", "XX0023", "MADE UP THIRD"))
            row = messages.locator(".m-table tbody tr", has_text="N00023").locator(".ui-rowbtn")
            row.wait_for(timeout=20000)
            row.click()
            h.check(area, "and a message of the new run names its four steps with links", appears(panel.locator("h2", has_text="N00023"), 5000) and panel.locator("a.ui-trace-name").count() == 4, panel.inner_text())
            errors = [line for line in own_errors(watch.console) if "ERR_CONNECTION_REFUSED" not in line]
            h.check(area, "no console error beyond the request this part cut off", not errors, "; ".join(errors[:3]))
    finally:
        other.program.stop()


FORM_AUDIT_JS = """() => {
  const bad = [];
  for (const el of document.querySelectorAll('.ui-editor input, .ui-editor select, .ui-editor textarea')) {
    if (el.type === 'radio') continue;
    const named = (el.labels && el.labels.length) || el.getAttribute('aria-label') || el.getAttribute('aria-labelledby');
    if (!named) bad.push('no name: ' + (el.id || el.name));
    for (const id of (el.getAttribute('aria-describedby') || '').split(' ').filter(Boolean)) if (!document.getElementById(id)) bad.push('aria-describedby has no ' + id);
    if (el.getAttribute('aria-invalid') === 'true' && !(el.getAttribute('aria-describedby') || '').includes('-e')) bad.push('invalid without its error: ' + el.id);
  }
  for (const g of document.querySelectorAll('.ui-editor .ui-group, .ui-editor .ui-checks, .ui-editor .ui-rows')) if (g.tagName !== 'FIELDSET') bad.push('a group that is not a fieldset');
  return bad;
}"""

MATRIX_CONFIG = EMPTY_CONFIG + """Steps:
  - Send:
      Matrix:
        Homeserver: http://127.0.0.1:9
        AccessToken: MADE-UP-TOKEN-ONE
        RoomID: '!made-up:example.invalid'
  - Send:
      JSONLines:
        Path: made-up.jsonl
  - Send:
      Apprise:
        URL: http://127.0.0.1:9
        URLs: ['json://127.0.0.1:9/made-up-one', 'json://127.0.0.1:9/made-up-two']
"""


FOCUS_CLEAR_JS = """() => {
  const el = document.activeElement;
  if (!el || el === document.body) return 'focus is on the page body';
  const r = el.getBoundingClientRect();
  const top = document.querySelector('.ui-topbar');
  const bar = document.querySelector('.ui-tabbar');
  const t = top && getComputedStyle(top).display !== 'none' ? top.getBoundingClientRect() : null;
  const b = bar && getComputedStyle(bar).display !== 'none' ? bar.getBoundingClientRect() : null;
  if (t && r.top < t.bottom - 1 && r.bottom > t.top) return 'under the top bar';
  if (b && r.bottom > b.top + 1 && r.top < b.bottom) return 'under the tab bar';
  return '';
}"""

KEYS_CONFIG = EMPTY_CONFIG + """Steps:
  - Send:
      Webhook:
        URL: http://127.0.0.1:9/first
  - Annotate:
      FAA:
        Enabled: false
"""


POSITION_CONFIG = EMPTY_CONFIG + """Steps:
  - Filter:
      Builtin:
        BelowDistanceNm: 50
  - Annotate:
      Tar1090:
        URL: http://127.0.0.1:9
  - Filter:
      Builtin:
        BelowDistanceNm: 60
        Military: true
  - Annotate:
      Tar1090:
        URL: http://127.0.0.1:9
        DatabaseFlags: true
  - Filter:
      Builtin:
        BelowDistanceNm: 70
        Military: true
"""


def open_step(page, n):
    """Selects the n-th step of the list with the keyboard (Enter on its row); on a phone that shows its editor."""
    row = page.locator(".ui-step-btn").nth(n)
    row.focus()
    page.keyboard.press("Enter")
    page.locator(".ui-editor h2").wait_for()


def check_pipeline_writes(h):
    """How the editor writes: the keyboard and focus at both sizes, rows, a refused reference, a program that stops while a
    value is typed, a change of address with a stored secret, and every module's form read for words and names."""
    for size in ("desktop", "phone"):
        pipeline_keys(h, size)
    check_pipeline_forms(h)


def pipeline_keys(h, size):
    """The keyboard cases of the editor at one size: the picker, the Enabled switch, Move, Revert, rows, Delete (focus never
    on the page body, under the top bar or under the tab bar), then a refused reference and a program that stops."""
    area = "pipeline"
    tag = f"{size}: "
    other = second_harness(h, f"keys-{size}", KEYS_CONFIG)

    def ok(name, cond, detail=""):
        h.check(area, tag + name, cond, detail)

    def clear(page, name):
        problem = page.evaluate(FOCUS_CLEAR_JS)
        ok(f"{name}: focus is on a control, clear of the bars", problem == "", problem)

    def to_list(page):
        # On a phone the list and the editor take the screen one at a time.
        if size == "phone" and page.locator(".p-layout[data-view='detail']").count():
            page.locator(".a-back").first.click()
            page.locator(".ui-step-btn").first.wait_for()

    try:
        draft = other.program.folder / "config.draft.yaml"
        with other.context(size=size) as (ctx, watch):
            page = ctx.new_page()
            page.goto(other.base + "/pipeline")
            page.wait_for_selector(".ui-steps .ui-step")
            # The picker opens on Enter and on Space, closes on Escape, and focus returns to the button.
            for key in ("Enter", "Space"):
                button = page.get_by_role("button", name="Add step").first
                button.focus()
                page.keyboard.press(key)
                dialog = page.get_by_role("dialog")
                opened = appears(dialog, 3000)
                page.keyboard.press("Escape")
                closed = until(page, "!document.querySelector('dialog[open]')", 3000)
                back = page.evaluate("document.activeElement.classList.contains('ui-addstep')")
                ok(f"the picker opens on {key}, closes on Escape and gives focus back to Add step", opened and closed and back)
            # The Enabled switch is shown while the file says off, and stays once the person turned it on.
            open_step(page, 1)
            switch = page.get_by_role("switch", name="Add from the registry")
            ok("the Enabled switch is shown while the file says off", switch.count() == 1)
            switch.focus()
            page.keyboard.press("Space")
            ok("the Enabled switch is written on", file_has(draft, "Enabled: true"))
            page.keyboard.press("Tab")
            page.wait_for_timeout(700)
            ok("the Enabled switch is still there after the editor was drawn again", switch.count() == 1 and switch.is_checked())
            switch.focus()
            clear(page, "the Enabled switch")
            # Revert step: a moved step goes back, and focus goes to the editor's heading, not to the page body.
            to_list(page)
            open_step(page, 0)
            down = page.get_by_role("button", name="Move down")
            down.focus()
            page.keyboard.press("Enter")
            until(page, "document.getElementById('ui-live') && /^Moved to step/.test(document.getElementById('ui-live').textContent)", 4000)
            clear(page, "Move down")
            revert = page.get_by_role("button", name="Revert step")
            ok("a moved step has Revert step", appears(revert, 4000))
            revert.focus()
            page.keyboard.press("Enter")
            try:
                revert.wait_for(state="detached", timeout=4000)
                reverted = True
            except Exception as err:
                if type(err).__name__ != "TimeoutError":
                    raise
                reverted = False
            ok("Revert step takes its button away once the step is back", reverted)
            focused = until(page, "document.activeElement && document.activeElement.matches('.ui-editor-head h2, .ui-step-btn')", 3000)
            ok("Revert step puts focus on the editor's heading or the step's row", focused, page.evaluate("document.activeElement && document.activeElement.outerHTML.slice(0, 60)"))
            clear(page, "Revert step")
            to_list(page)
            ok("the step is back in its place", "Webhook" in page.locator(".ui-step-btn").nth(0).inner_text())
            # Add a step, move it, type rows.
            add_step(page, "Geofence")
            ok("three steps are listed", page.locator(".ui-step-btn").count() == 3)
            up = page.get_by_role("button", name="Move up")
            up.focus()
            page.keyboard.press("Enter")
            said = until(page, "document.getElementById('ui-live') && document.getElementById('ui-live').textContent === 'Moved to step 2 of 3.'", 4000)
            ok("Move up says 'Moved to step 2 of 3.'", said)
            ok("Move up keeps focus on a Move button", page.evaluate("/^Move /.test(document.activeElement.textContent)"), page.evaluate("document.activeElement.textContent"))
            clear(page, "Move up")
            ok("the step that moved is selected", page.locator(".ui-step-btn").nth(1).get_attribute("aria-current") == "true")
            # Each step waits for the page to draw what the one before made: a row is drawn after the program has answered.
            # Every write is held for 1.5 s, as a busy machine holds it: two rows are made, the name is typed and left (its
            # write is held), and a third row is asked for during that hold. The first row must keep its text, and the list
            # must end with three rows, each with its own box.
            held = [0]  # writes held now

            def slow(route):
                if route.request.method == "POST":
                    held[0] += 1
                    try:
                        page.wait_for_timeout(1500)
                    finally:
                        held[0] -= 1
                route.continue_()

            page.route("**/api/draft/ops", slow)
            try:
                page.get_by_role("button", name="Add zone").click()
                until(page, "document.querySelectorAll('.ui-set-row').length === 1", 15000)
                page.get_by_role("button", name="Add zone").click()
                until(page, "document.querySelectorAll('.ui-set-row').length === 2", 15000)
                first = page.locator(".ui-set-row").nth(0).get_by_label("Name", exact=True)
                first.fill("First zone")
                first.blur()
                page.get_by_role("button", name="Add zone").click()
                three = until(page, "document.querySelectorAll('.ui-set-row').length === 3", 15000)
                # Once every held write has gone through and the page has drawn what they made.
                for _ in range(150):  # not time.sleep: the page's events (the held routes) are handled while the page waits
                    if held[0] == 0:
                        break
                    page.wait_for_timeout(100)
                settled = held[0] == 0
                until(page, "document.querySelectorAll('.ui-set-row').length === 3", 15000)
                # By condition: the first row shows its text again, with three rows listed (a loss shows as the last value read).
                until(page, "(() => { const r = document.querySelectorAll('.ui-set-row'); const i = r[0] && r[0].querySelector('input'); return r.length === 3 && !!i && i.value === 'First zone'; })()", 5000)
                shown_name = page.locator(".ui-set-row").nth(0).get_by_label("Name", exact=True).input_value()
                rows = page.locator(".ui-set-row").count()
            finally:
                page.unroute_all(behavior="ignoreErrors")
            ok("a row typed in keeps its text, and three rows are listed, when a row is added while the write of the text is held", three and settled and shown_name == "First zone" and rows == 3, f"rows {rows}, first name {shown_name!r}")
            # The scroll padding clears the bars that stick to the top and the bottom.
            room = page.evaluate("""() => {
              const stuck = (el) => el && getComputedStyle(el).display !== 'none' && ['sticky', 'fixed'].includes(getComputedStyle(el).position) ? el.getBoundingClientRect().height : 0;
              const root = getComputedStyle(document.documentElement);
              return [parseFloat(root.scrollPaddingTop) - stuck(document.querySelector('.ui-topbar')), parseFloat(root.scrollPaddingBottom) - stuck(document.querySelector('.ui-tabbar'))];
            }""")
            # A value that is missing (NaN, shown as null) is a failure: min() would skip it.
            ok("a focused control is scrolled clear of the bars that stick (top bar, tab bar)", len(room) == 2 and all(isinstance(v, (int, float)) and math.isfinite(v) and v >= 0 for v in room), str(room))
            # Delete: focus goes to a step of the list, then to Add step when none is left.
            for left in (2, 1):
                delete = page.get_by_role("button", name="Delete step")
                delete.focus()
                page.keyboard.press("Enter")
                until(page, f"document.querySelectorAll('.ui-step-btn').length === {left} && document.activeElement.classList.contains('ui-step-btn')", 6000)
                ok(f"Delete step moves focus to a step of the list ({left} left)", page.evaluate("document.activeElement.classList.contains('ui-step-btn')"), page.evaluate("document.activeElement.outerHTML.slice(0, 60)"))
                clear(page, f"Delete step ({left} left)")
                open_step(page, 0)
            page.get_by_role("button", name="Delete step").click()
            page.get_by_role("heading", name="No steps yet").wait_for()
            ok("deleting the last step moves focus to Add step", page.evaluate("document.activeElement.classList.contains('ui-addstep')"))
            # A value that is a reference: refused, the program's refusal is shown in labels.json words, the text stays.
            add_step(page, "Webhook")

            def refuse(route):
                if "MADE_UP_VAR" in (route.request.post_data or ""):
                    route.fulfill(status=422, content_type="application/json", body=json.dumps({"error": "reference", "index": 0, "path": ["Steps", 0, "Send", "Webhook", "URL"], "message": "raw program words"}))
                else:
                    route.continue_()

            page.route("**/api/draft/ops", refuse)
            box = page.get_by_label("Webhook address", exact=True)
            box.fill("${MADE_UP_VAR}")
            box.blur()
            # The refusal asks for the password (the dialog's own check is check_password); cancelled, it stands under the box.
            ok("a refused reference opens the password dialog", appears(page.locator("dialog.ui-password"), 6000))
            page.keyboard.press("Escape")
            ok("Escape cancels the password dialog", poll(lambda: page.locator("dialog.ui-password").count() == 0, 5))
            error = page.locator(".ui-editor .field-error")
            shown = appears(error, 6000)
            text = error.first.inner_text() if shown else ""
            ok("a typed reference is answered under its box in the page's words", shown and "environment variable" in text and "raw program words" not in text, text)
            ok("the box keeps the typed text and is marked invalid", box.input_value() == "${MADE_UP_VAR}" and box.get_attribute("aria-invalid") == "true")
            ok("the box names its error", (box.get_attribute("aria-describedby") or "").split(" ")[0] == error.first.get_attribute("id"))
            ok("nothing was saved for the refused reference", not draft.exists() or "MADE_UP_VAR" not in draft.read_text(encoding="utf-8"))
            page.unroute("**/api/draft/ops")
            box.fill("http://127.0.0.1:9/typed")
            right_after = error.count()
            box.blur()
            saved = file_has(draft, "127.0.0.1:9/typed")
            count_now = error.count()
            seen = error.first.evaluate("e => e.parentElement.outerHTML.slice(0, 400)") if count_now else ""
            ok("typing over a refused value takes its error away at once", right_after == 0, f"{right_after} errors shown")
            ok("a plain value replaces it and is saved", saved and count_now == 0, f"saved {saved}, errors shown right after typing {right_after}, now {count_now}: {seen}")
            # The program stops while a value is typed: the value stays, and the page offers to apply it again.
            # The saved address is stored and shown as Set; Replace opens the box again.
            page.get_by_role("button", name="Replace").first.click()
            box.fill("http://127.0.0.1:9/while-stopped")
            other.program.stop()
            box.blur()
            note = page.locator(".p-notes .notice")
            shown = appears(note, 10000)
            ok("a program that stops while a value is typed gives a notice with Apply again", shown and page.locator(".p-notes").get_by_role("button", name="Apply again").count() == 1, note.first.inner_text() if shown else "")
            ok("the typed value is still in its box", box.input_value() == "http://127.0.0.1:9/while-stopped")
    finally:
        other.program.stop()


# How many modules there are to pick from. A new one makes it more.
MODULES = 30


def check_pipeline_forms(h):
    """A change of address with a stored secret (also after another step was shown and this one is back), every module's
    form read for words and names, and no motion under prefers-reduced-motion."""
    area = "pipeline"
    # A change of address with a stored secret waits until the secret is entered again.
    held = second_harness(h, "hold-pipeline", MATRIX_CONFIG)
    try:
        draft = held.program.folder / "config.draft.yaml"
        with held.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(held.base + "/pipeline")
            page.locator(".ui-editor h2").wait_for()
            server = page.get_by_label("Server address", exact=True)
            server.fill("http://127.0.0.1:10")
            server.blur()
            warn = page.locator(".ui-warn-line", has_text="Enter this again")
            shown = appears(warn, 6000)
            page.wait_for_timeout(800)
            h.check(area, "a changed address with a stored secret asks for the secret again", shown)
            h.check(area, "nothing is written while the secret is missing", not draft.exists())
            # Another step is selected and this one comes back: the secret is still asked for, and nothing of the change is in
            # the draft. The step's row says it needs a value while another step is shown.
            page.locator(".ui-step-btn").nth(1).click()
            page.locator(".ui-editor h2", has_text="JSON Lines").wait_for()
            needs = page.locator(".ui-step-btn").nth(0).locator(".ui-needs")
            h.check(area, "a step that waits for a secret says 'Needs a value' in its row while another step is shown", appears(needs, 3000) and "Needs a value" in needs.inner_text())
            page.locator(".ui-step-btn").nth(0).click()
            page.locator(".ui-editor h2", has_text="Matrix").wait_for()
            h.check(area, "back on the step, the secret is asked for again and the address is the one typed", appears(warn, 3000) and page.get_by_label("Server address", exact=True).input_value() == "http://127.0.0.1:10")
            h.check(area, "nothing of the change is in the draft file after the step was left and came back", not draft.exists() or "127.0.0.1:10" not in draft.read_text(encoding="utf-8"))
            token = page.get_by_label("Access token", exact=True)
            token.fill("MADE-UP-TOKEN-TWO")
            token.blur()
            h.check(area, "the secret entered again releases the change", file_has(draft, "127.0.0.1:10") and file_has(draft, "MADE-UP-TOKEN-TWO"))
            h.check(area, "the request for it goes away", warn.count() == 0)
            # A list of stored addresses is not in a box: it says how many there are, and Replace takes new ones for all.
            page.locator(".ui-step-btn").nth(2).click()
            page.locator(".ui-editor h2", has_text="Apprise").wait_for()
            many = page.get_by_label("Notification addresses", exact=True)
            said = page.locator(".ui-editor").inner_text()
            h.check(area, "a list of stored addresses says how many there are, and shows no box", "2 stored" in said and "[object" not in said and not many.is_visible(), said[:400])
            for theme in ("light", "dark"):
                page.emulate_media(color_scheme=theme)
                h.shot(page, "pipeline-stored-list-" + theme)
            page.get_by_role("button", name="Replace Notification addresses").click()
            h.check(area, "Replace gives an empty box", many.is_visible() and many.input_value() == "")
            many.fill("json://127.0.0.1:9/made-up-three\njson://127.0.0.1:9/made-up-four")
            many.blur()
            h.check(area, "new addresses ask for the server's address again", appears(warn, 6000))
            page.get_by_label("Server address", exact=True).fill("http://127.0.0.1:9/")
            page.get_by_label("Server address", exact=True).blur()
            h.check(area, "the new addresses take the place of all of the stored ones", file_has(draft, "made-up-four") and "made-up-one" not in draft.read_text(encoding="utf-8") and "object" not in draft.read_text(encoding="utf-8"))
    finally:
        held.program.stop()
    # Every module's form: no option name in the text, a name and a described-by for each control, groups as fieldsets.
    every = second_harness(h, "all-modules-pipeline", EMPTY_CONFIG)
    try:
        with every.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(every.base + "/pipeline")
            page.get_by_role("heading", name="No steps yet").wait_for()
            page.get_by_role("button", name="Add step").first.click()
            dialog = page.get_by_role("dialog")
            dialog.wait_for()
            labels_ = [t.split("\n")[0] for t in dialog.locator("button.ui-pick").all_inner_texts()]
            page.keyboard.press("Escape")
            # What the picker lists is what is looked at below: with an empty list the two checks would say nothing.
            h.check(area, "the picker lists every module", len(labels_) >= MODULES, f"{len(labels_)}: {labels_}")
            words_found, problems = [], []
            for number, label in enumerate(labels_):
                add_step(page, label, number)
                if label == "Conditions":
                    for _ in range(80):
                        page.locator(".ui-addcond:not(.ui-addexc)").first.click()
                        picker = page.get_by_role("dialog")
                        picker.wait_for()
                        if picker.locator("button.ui-pick").count() == 0:
                            page.keyboard.press("Escape")
                            break
                        picker.locator("button.ui-pick").first.click()
                        picker.wait_for(state="hidden")
                text = page.locator(".ui-editor").inner_text()
                words_found += [f"{label}: {w}" for w in every.schema_words if re.search(rf"\b{re.escape(w)}\b", text)]
                problems += [f"{label}: {p}" for p in page.evaluate(FORM_AUDIT_JS)]
            h.check(area, f"{len(labels_)} modules: no option name in any form", not words_found, "; ".join(words_found[:5]))
            h.check(area, "every control has a name, points at what exists, and groups are fieldsets", not problems, "; ".join(problems[:5]))
    finally:
        every.program.stop()
    # A distance condition warns that it needs a position only while no step above it adds one: here the first distance step
    # has none above it (the annotator is below), the third has one above.
    positions = second_harness(h, "position-pipeline", POSITION_CONFIG)
    try:
        with positions.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(positions.base + "/pipeline")
            page.locator(".ui-step-btn").nth(2).wait_for()
            note = "Needs a position from an Annotate step above."
            for n, expect, distance in ((0, True, "50"), (2, False, "60")):
                open_step(page, n)
                # The editor is this step's once its distance box shows this step's number; then its notes are drawn.
                if not until(page, "[...document.querySelectorAll('.ui-editor input')].some((i) => i.value === " + repr(distance) + ")", 10000):
                    h.check(area, f"step {n + 1}: its editor is drawn with its distance", False, page.locator(".ui-editor").inner_text()[:160])
                    continue
                shown = page.locator(".ui-editor .ui-warn", has_text=note).count() == 1
                h.check(area, f"step {n + 1}: a distance condition {'warns of a missing' if expect else 'does not warn of a'} position", shown == expect, page.locator(".ui-editor").inner_text()[:160])
                page.locator(".ui-editor .ui-addcond:not(.ui-addexc)").first.click()
                picker = page.get_by_role("dialog")
                picker.wait_for()
                pick = picker.locator("button.ui-pick", has_text="Closer than").first
                noted = pick.count() == 1 and note in pick.inner_text()
                h.check(area, f"step {n + 1}: the condition picker {'notes' if expect else 'does not note'} the missing position", noted == expect, pick.inner_text() if pick.count() else "no Closer than choice")
                page.keyboard.press("Escape")
            # The same rule for what else a condition can need. The tar1090 step above the third step adds a position and
            # no database flags; the one above the fifth is told to add them.
            flags = "Needs database flags from an Annotate step above."
            for n, expect, distance in ((2, True, "60"), (4, False, "70")):
                open_step(page, n)
                if not until(page, "[...document.querySelectorAll('.ui-editor input')].some((i) => i.value === " + repr(distance) + ")", 10000):
                    h.check(area, f"step {n + 1}: its editor is drawn with its distance", False, page.locator(".ui-editor").inner_text()[:160])
                    continue
                shown = page.locator(".ui-editor .ui-warn", has_text=flags).count() == 1
                h.check(area, f"step {n + 1}: the Military condition {'warns of missing' if expect else 'does not warn of'} database flags", shown == expect, page.locator(".ui-editor").inner_text()[:240])
                h.check(area, f"step {n + 1}: with a position added above, its distance condition does not warn", page.locator(".ui-editor .ui-warn", has_text=note).count() == 0)
    finally:
        positions.program.stop()
    # A read of the config that is answered late, with what was true before the new run started, is not the Pipeline
    # page's last word (Settings has the same case). The first read after Apply is held until the page was told of the
    # new run, while the reads asked after it are answered at once with the applied config; the held one is then given
    # the config as it was before Apply (the draft still there, the old value running). The page must end on the applied
    # config, not on that answer: the step has no mark of a change, and the page says nothing of a draft. (The draft bar
    # says Applied over the old draft too, and a page that takes the answer for the last word draws the list again only
    # when the next status comes.)
    late = second_harness(h, "late-pipeline", EMPTY_CONFIG + "Steps:\n  - Filter:\n      Builtin:\n        MinTextLength: 5\n")
    try:
        with late.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(late.base + "/pipeline")
            page.locator(".ui-editor h2").wait_for()
            box = page.get_by_label("Text at least (characters)", exact=True)
            box.fill("9")
            box.blur()
            poll(lambda: draft_changes(late, ctx), 10)
            row = page.locator(".ui-step-btn").first
            drafted = "/The draft can be used, with a warning/.test(document.getElementById('page').innerText)"  # there is no receiver
            changed = until(page, "document.querySelector('.ui-step .ui-changed') && /Text length at least 9/.test(document.querySelector('.ui-step-btn').textContent) && " + drafted, 8000)
            stale = ctx.request.get(late.base + "/api/config")
            run_before = late.api(ctx, "/api/status")[1]["run"]["id"]
            holding, held = [True], []

            def hold(route):
                # Only the first read is held: the ones asked after it go through (or wait behind it, if the page reads one at a time).
                if holding[0] and route.request.method == "GET" and not held and not released[0]:
                    held.append(route)
                else:
                    route.continue_()

            released = [False]

            def release():
                released[0] = True
                while held:
                    route = held.pop(0)
                    try:
                        route.fulfill(response=stale)
                    except Exception:
                        pass

            new_run = False
            page.route("**/api/config", hold)
            try:
                page.locator("button:visible", has_text="Apply draft").first.click()
                for _ in range(200):
                    now = late.api(ctx, "/api/status")[1]
                    if now["run"]["id"] != run_before and now["run"]["state"] == "running":
                        new_run = True
                        break
                    page.wait_for_timeout(200)
                told = told_applied(page)  # an answer let go before that is not the last one: the news still makes the page ask
                page.wait_for_timeout(1000)  # the reads that were let through are answered: the held one is the last
                poll(lambda: page.evaluate("true") and held, 15)
                held_count = len(held)
                release()
                page.wait_for_timeout(1000)  # what the page would do with it, it does now
                ended = until(page, "document.querySelector('.ui-step') && !document.querySelector('.ui-step .ui-changed') && !" + drafted, 15000)
            finally:
                release()
                page.unroute_all(behavior="ignoreErrors")
            bar = " ".join(page.locator(".ui-draftbar:visible").all_inner_texts())
            h.check(area, "a late answer from before the new run is not the page's last word",
                    changed and new_run and told and held_count >= 1 and ended and "Draft" not in bar and "Text length at least 9" in row.inner_text() and not (draft_changes(late, ctx) or []),
                    f"changed {changed}, new run {new_run}, told {told}, held {held_count}, ended {ended}, bar {bar[:60]!r}, first step {row.inner_text()[:60]!r}")
    finally:
        late.program.stop()
    motion_check(h, area, h, "/pipeline")


REPLAY_CONFIG = ROOT / "testdata" / "gui" / "replay.yaml"
REPLAY_RECORDING = ROOT / "testdata" / "gui" / "recording"
# The made-up draft of the Replay check: it loosens the text length (the short message is newly sent) and tightens the
# distance (the one 30 miles out is no longer sent). TestGUIRecordingReplays has the same two edits.
REPLAY_DRAFT = [
    {"op": "set", "path": ["Steps", 0, "Filter", "Builtin", "MinTextLength"], "value": 8},
    {"op": "set", "path": ["Steps", 2, "Filter", "Builtin", "BelowDistanceNm"], "value": 20},
]


def replay_program(h, name, config_text, recording=True):
    """A program of its own over the made-up recording of testdata/gui (or none), set up and signed in."""
    if recording:
        shutil.copytree(REPLAY_RECORDING, h.tmp / name / "recording")
    return second_harness(h, name, config_text)


def draft_ops(h, ctx, ops):
    """Sends draft operations on the right revision, as the page does. Returns the answer's status."""
    _, config = h.api(ctx, "/api/config")
    rev = (config["draft"] or config["running"])["rev"]
    return ctx.request.post(h.base + "/api/draft/ops", data={"rev": rev, "ops": ops}).status


MIN_HOLD_SECONDS = 15  # how long a replay must last for Stop to be pressed in time on a slow or busy machine
REPLAY_MOST_LINES = 100_000  # the most lines one replay reads (replayMaxLines in the program)


def bulk_segment(folder, first_seq, count):
    """More made-up lines for the recording, so that a replay lasts long enough to be seen and stopped: one made-up
    line a second, each with a made-up tail, and none annotated. The lines are short, so that the most a replay
    reads fits in the size the recording is kept to."""
    texts = ["LATE", "GATE B12 OK", "DEP KAAA ARR KBBB ETA 1530Z FUEL 4.2", "ON STAND 14 GATE B7 PAX 112"]
    path = Path(folder) / "recording" / f"raw-{first_seq:012d}.jsonl"
    with open(path, "w", encoding="utf-8", newline="\n") as out:
        for i in range(count):
            out.write(json.dumps({
                "timestamp": 1766412000 + i, "station_id": "TEST-STATION", "mode": "2", "label": "H1", "block_id": "3",
                "tail": f"N{i % 900:05d}", "flight": f"XX{i % 900:04d}", "msgno": f"M{i % 100:02d}A", "text": texts[i % 4],
            }, separators=(",", ":")) + "\n")
    return path


def replay_to_end(h, ctx, timeout=120):
    """Starts a replay of everything and waits for the program to end it. Returns the job and the result it answers."""
    started = ctx.request.post(h.base + "/api/replay", data={"range": "all"})
    if started.status != 202 and started.status != 200:
        raise RuntimeError(f"the program answered {started.status} to a replay: {started.text()}")
    deadline = time.time() + timeout
    while time.time() < deadline:
        _, body = h.api(ctx, "/api/replay")
        if body["job"] and body["job"]["state"] != "running":
            return body["job"], body["result"]
        time.sleep(0.2)
    raise RuntimeError("a replay did not end in time")


def hold_recording(h, ctx, probe_lines=10_000, small_lines=2_000):
    """Makes the recording of program h long enough to hold a replay open. Two probes of different sizes are replayed
    to the end, and the program's own seconds for each are taken: the difference of the lines over the difference of
    the seconds is the rate without the start of the program's helper, which both probes pay alike. The recording then
    gets as many lines as the program reads at most, or fewer if that holds a replay for a minute at that rate. This is
    a sizing; that the replay really was still running when Stop was pressed is asserted from the program's status at
    that moment. Returns the lines, the rate and the seconds the sizing says it holds."""
    seen = []
    for lines in (small_lines, probe_lines):
        bulk_segment(h.program.folder, 10, lines)
        job, result = replay_to_end(h, ctx)
        if job["state"] != "done" or not result:
            raise RuntimeError(f"the probe replay of {lines} lines did not finish: {job}")
        seen.append((result["running"]["read"], result["running"]["seconds"]))
    (read_a, sec_a), (read_b, sec_b) = seen
    # A floor on the difference keeps a quick machine from an absurd rate; the cap on the lines then decides.
    rate = (read_b - read_a) / max(sec_b - sec_a, 0.05)
    lines = min(REPLAY_MOST_LINES - 9, int(rate * 60))
    bulk_segment(h.program.folder, 10, lines)
    return {"lines": lines + 9, "rate": rate, "seconds": (lines + 9) / rate}


def replay_text(page, selector):
    return page.locator(selector).first.inner_text()


REPLAY_LAYOUT_JS = """() => {
    const q = (sel, root = document) => root.querySelector(sel);
    const box = (e) => e.getBoundingClientRect();
    const hit = (a, b) => a.left < b.right - 0.5 && a.right > b.left + 0.5 && a.top < b.bottom - 0.5 && a.bottom > b.top + 0.5;
    const out = {};
    const region = q('.r-rows'); const rr = box(region);
    // The header's cells are what sticks (the thead's own box scrolls away with the rows): their band across the region.
    const cell = q('.r-table thead th'); const open = q('.r-table tr[data-expanded]'); const ae = document.activeElement;
    const hb = { top: box(cell).top, bottom: box(cell).bottom, left: rr.left, right: rr.right };
    out.headGap = Math.round(hb.top - rr.top);
    out.rowHitsHead = hit(box(open), hb);
    out.focusHitsHead = hit(box(ae), hb);
    out.focusOnRow = !!open.contains(ae);
    // How many characters the first row's Text cell shows: the width it has, in digits of its own font.
    const td = q('.r-table tbody tr[data-id] td[data-col="text"]'); const cs = getComputedStyle(td);
    const probe = document.createElement('span');
    probe.style.position = 'absolute'; probe.style.visibility = 'hidden'; probe.style.whiteSpace = 'nowrap';
    probe.textContent = '0'.repeat(12); td.append(probe);
    const twelve = box(probe).width; probe.remove();
    out.textRoom = td.clientWidth - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight);
    out.textNeed = twelve;
    out.badMarks = [];
    for (const cell of document.querySelectorAll('.r-table tbody tr[data-id] td[data-col="running"], .r-table tbody tr[data-id] td[data-col="draft"]')) {
        const cb = box(cell);
        const cut = cell.scrollWidth > cell.clientWidth + 1 || cb.right > rr.right + 1 || cb.left < rr.left - 1;
        const marks = [...cell.querySelectorAll('.mark')].filter((m) => box(m).right > cb.right + 1);
        if (cut || marks.length) out.badMarks.push(cell.textContent.trim().slice(0, 40));
    }
    out.columns = getComputedStyle(q('.r-cols')).gridTemplateColumns.split(' ').filter(Boolean).length;
    out.regionCut = region.scrollWidth - region.clientWidth;
    const totals = q('.r-scroll');
    out.totalsCut = totals ? totals.scrollWidth - totals.clientWidth : 0;
    out.pageOver = document.documentElement.scrollWidth - window.innerWidth;
    const step = q('.r-bystep tbody th[data-step]');
    out.stepWidth = step ? Math.round(box(step).width) : 0;
    out.tallCaptions = [];
    for (const c of document.querySelectorAll('.r-captions .caption')) {
        const lines = box(c).height / parseFloat(getComputedStyle(c).lineHeight);
        if (lines > 4.05) out.tallCaptions.push(Math.round(lines * 10) / 10);
    }
    // A count is never broken. On a phone the words after it may go to a second line; nothing may run out of its cell.
    out.wrappedNumbers = [];
    const whole = window.innerWidth < 768 ? '.r-bystep td.num .r-n' : '.r-bystep td.num .mark, .r-bystep td.num .r-n';
    for (const m of document.querySelectorAll(whole)) {
        const lines = box(m).height / parseFloat(getComputedStyle(m).lineHeight);
        if (lines > 1.6) out.wrappedNumbers.push(m.textContent.trim().slice(0, 30));
    }
    out.spilled = [];
    for (const m of document.querySelectorAll('.r-bystep td.num .mark, .r-bystep td.num .r-n, .r-table td .ui-mark-at')) {
        const cell = m.closest('td');
        if (box(m).right > box(cell).right + 1) out.spilled.push(m.textContent.trim().slice(0, 30));
    }
    // "at step 3" is never broken word by word.
    out.brokenAt = [...document.querySelectorAll('.r-table td .ui-mark-at')].filter((m) => box(m).height / parseFloat(getComputedStyle(m).lineHeight) > 1.6).length;
    return out;
}"""


# After a Tab inside the open row: null when focus has left the row, "" when it is clear of the sticky header, else what is under it.
REPLAY_FOCUS_JS = """() => {
    const ae = document.activeElement;
    const open = document.querySelector('.r-table tr[data-expanded]');
    const detail = document.querySelector('.ui-table-detail');
    if (!ae || !((open && open.contains(ae)) || (detail && detail.contains(ae)))) return null;
    // The header's cells are what sticks: their band across the rows region.
    const cell = document.querySelector('.r-table thead th');
    if (!cell || !cell.getClientRects().length) return '';
    const a = ae.getBoundingClientRect(), c = cell.getBoundingClientRect(), r = document.querySelector('.r-rows').getBoundingClientRect();
    const b = { top: c.top, bottom: c.bottom, left: r.left, right: r.right };
    const hit = a.left < b.right - 0.5 && a.right > b.left + 0.5 && a.top < b.bottom - 0.5 && a.bottom > b.top + 0.5;
    return hit ? ae.tagName + ' ' + ae.textContent.trim().slice(0, 30) : '';
}"""


def replay_layout(h, rep, area):
    """The large result (the 10,000-line probe replay the Stop case leaves as the previous result), with a row opened by
    the keyboard, measured at 1280, 1024, 768, 390 and 320 px: the open row and the focus are never under the sticky
    header, the by-step names and captions have room, the message text shows, no outcome is cut, and the page does not
    scroll sideways. Screenshots at 1280 and 390 in both themes."""
    for theme, width, height in [("light", 1920, 1080), ("light", 1500, 900), ("light", 1499, 900), ("light", 1280, 800), ("dark", 1280, 800), ("light", 1024, 768), ("light", 768, 1024), ("light", 390, 844), ("dark", 390, 844), ("light", 320, 640)]:
        label = f"the large replay result, {theme} {width} px"
        with rep.context(theme, (width, height)) as (ctx, _):
            page = ctx.new_page()
            page.goto(rep.base + "/replay")
            if not need(h, area, f"{label}: the result is drawn", page.locator(".r-sentence"), 30000):
                h.shot(page, f"replay-large-missing-{theme}-{width}")
                return
            h.check(area, f"{label}: it is the 10,009-line result", "10,009 lines" in page.locator(".r-source").inner_text(), page.locator(".r-source").inner_text())
            page.locator('.r-seg input[value="all"]').check()
            poll(lambda: page.locator(".r-table tbody tr[data-id]").count() >= 30, 20)
            # The row is reached and opened by the keyboard, down the list, not at its top.
            rowbtns = page.locator(".r-table tbody tr[data-id] .ui-rowbtn")
            rowbtns.nth(24).focus()
            page.keyboard.press("Enter")
            page.locator(".ui-table-detail").wait_for()
            at_rest(page)
            m = page.evaluate(REPLAY_LAYOUT_JS)
            phone = width < 768
            if not phone:
                h.check(area, f"{label}: no empty band above the table's header", m["headGap"] <= 2, f"{m['headGap']} px")
                h.check(area, f"{label}: the open row is below the sticky header", not m["rowHitsHead"] and m["focusOnRow"], str(m))
                h.check(area, f"{label}: the focused control is not under the header", not m["focusHitsHead"], str(m))
                h.check(area, f"{label}: the Text cell has room for at least 12 characters", m["textRoom"] >= m["textNeed"] - 1, f"{m['textRoom']:.0f} px of {m['textNeed']:.0f}")
            else:
                h.check(area, f"{label}: the focused control is not under the header", not m["focusHitsHead"], str(m))
                h.check(area, f"{label}: the Text line has room for at least 12 characters", m["textRoom"] >= m["textNeed"] - 1, f"{m['textRoom']:.0f} px of {m['textNeed']:.0f}")
            h.check(area, f"{label}: By step and Messages are side by side only from 1500 px", m["columns"] == (2 if width >= 1500 else 1), f"{m['columns']} columns")
            h.check(area, f"{label}: no outcome mark is cut by its cell or the region's edge", not m["badMarks"], "; ".join(m["badMarks"][:3]))
            h.check(area, f"{label}: neither the rows nor the totals scroll sideways", m["regionCut"] <= 1 and m["totalsCut"] <= 1, f"rows {m['regionCut']} px, totals {m['totalsCut']} px")
            h.check(area, f"{label}: the page does not scroll sideways", m["pageOver"] <= 1, f"{m['pageOver']} px")
            if width >= 768:
                h.check(area, f"{label}: the step's name has at least 120 px", m["stepWidth"] >= 120, f"{m['stepWidth']} px")
            h.check(area, f"{label}: no caption is taller than four lines", not m["tallCaptions"], str(m["tallCaptions"]))
            h.check(area, f"{label}: no count or mark in the totals is broken over lines", not m["wrappedNumbers"], "; ".join(m["wrappedNumbers"][:3]))
            h.check(area, f"{label}: no count, mark or step place runs out of its cell", not m["spilled"], "; ".join(m["spilled"][:3]))
            h.check(area, f"{label}: 'at step n' is never broken over lines", m["brokenAt"] == 0, str(m["brokenAt"]))
            if width in (1280, 390):
                h.shot(page, f"replay-large-{theme}-{width}")
            # The state in which a header covers a row: the rows scrolled so that the open row starts at the region's top.
            # The header stays at the top of the region (no row shows above it), and tabbing through the row's controls
            # brings each one clear of the header.
            if not phone:
                gap = page.evaluate("""() => {
                    const region = document.querySelector('.r-rows'), open = document.querySelector('.r-table tr[data-expanded]');
                    region.scrollTop += open.getBoundingClientRect().top - region.getBoundingClientRect().top;
                    return Math.round(document.querySelector('.r-table thead th').getBoundingClientRect().top - region.getBoundingClientRect().top);
                }""")
                h.check(area, f"{label}: with the rows scrolled, the header is at the top of its region and no row shows above it", abs(gap) <= 2, f"{gap} px")
            under, stops = [], 0
            for _ in range(10):
                page.keyboard.press("Tab")
                page.wait_for_timeout(60)
                where = page.evaluate(REPLAY_FOCUS_JS)
                if where is None:
                    break
                stops += 1
                if where:
                    under.append(where)
            h.check(area, f"{label}: tabbing through the open row ({stops} stops) never leaves focus under the header", stops > 0 and not under, "; ".join(under[:3]) or f"{stops} stops")


def check_replay(h):
    """The Replay page over the made-up recording of testdata/gui (nine lines) and a made-up draft: never replayed,
    Run replay with no draft, with a draft, progress and Stop with the previous result kept, a draft edit marking the
    result out of date, Not checked in the totals, rows by change with both traces, the keyboard; then recording off,
    on but empty, and the program not answering. Light and dark at 1280 and 390 px."""
    area = "replay"
    text = REPLAY_CONFIG.read_text(encoding="utf-8")
    rep = off = empty_h = kept = None
    try:
        rep = replay_program(h, "replay", text)
        off = replay_program(h, "replayoff", text.replace("KeepMegabytes: 20", "KeepMegabytes: 0"), recording=False)
        empty_h = replay_program(h, "replayempty", text, recording=False)
        # Recording off, with the made-up lines still kept from before.
        kept = replay_program(h, "replaykept", text.replace("KeepMegabytes: 20", "KeepMegabytes: 0"))
        with rep.context() as (ctx, _):
            ok = poll(lambda: rep.api(ctx, "/api/status")[1]["recording"]["lines"] == 9, 20)
            h.check(area, "the program counts the nine made-up lines of the recording", ok)

        # ---- Never replayed, no draft ----
        with rep.visit(area, "/replay", "replay-never") as opened:
            for o in opened:
                o.page.get_by_role("heading", name="Replay", exact=True).wait_for()
                o.page.get_by_text("Nothing has been replayed yet").wait_for()
                o.audit()
                o.check("the source line says what the recording holds, in the set zone with UTC in brackets",
                        "9 lines" in o.page.locator(".r-source").inner_text() and re.search(r"EST.*\(.*\d\d:\d\d(:\d\d)? UTC\)", o.page.locator(".r-source").inner_text(), re.S) is not None,
                        o.page.locator(".r-source").inner_text())
                o.check("Run replay is the one primary action", o.page.locator(".btn-primary").count() == 1 and o.page.get_by_role("button", name="Run replay").get_attribute("class").find("btn-primary") >= 0)
                o.check("it says there is no draft to compare", o.page.get_by_text("There is no draft to compare").count() == 1)
                o.check("with no draft the sentence names the running config only", replay_text(o.page, ".r-none").endswith("through the running config.") and "draft" not in replay_text(o.page, ".r-none"), replay_text(o.page, ".r-none"))
                o.check("the label of the source line is in the text face, the times are data", o.page.evaluate("""() => {
                    const font = (e) => getComputedStyle(e).fontFamily;
                    const label = document.querySelector('.r-source-label');
                    return !!label && font(label) === font(document.body) && font(document.querySelector('.r-source .ui-time')) !== font(label);
                }"""))
                o.check("a replay with no draft has no result to show yet", o.page.locator(".r-result").count() == 0)

        # ---- The flow, in one page: no draft, then a draft, then the keyboard ----
        with rep.context("light", "desktop") as (ctx, watch):
            page = ctx.new_page()
            before = len(watch.console)
            page.goto(rep.base + "/replay")
            page.get_by_text("Nothing has been replayed yet").wait_for()
            # The keyboard reaches Run replay, and Enter runs it.
            reached = False
            for _ in range(30):
                page.keyboard.press("Tab")
                if page.evaluate("document.activeElement.textContent.trim()") == "Run replay":
                    reached = True
                    break
            h.check(area, "the keyboard reaches Run replay", reached)
            page.keyboard.press("Enter")
            page.locator(".r-sentence").wait_for(timeout=30000)
            h.check(area, "with no draft the sentence is the running config's alone", replay_text(page, ".r-sentence") == "Running would send 6 messages.", replay_text(page, ".r-sentence"))
            heads = page.locator(".r-bystep thead th").all_inner_texts()
            h.check(area, "with no draft the totals have a Running column and no Draft column", heads == ["Step", "Running"], str(heads))
            h.check(area, "with no draft the page still says there is no draft to compare", page.get_by_text("There is no draft to compare").count() == 1)
            h.check(area, "with no draft there is no change filter", page.locator(".r-seg").count() == 0)
            page.wait_for_selector(".r-table tbody tr[data-id]")
            h.check(area, "the rows of the replay are listed", page.locator(".r-table tbody tr[data-id]").count() == 9, str(page.locator(".r-table tbody tr[data-id]").count()))

            # A draft is made elsewhere: the page learns of it and calls the result out of date.
            h.check(area, "the made-up draft is accepted", draft_ops(rep, ctx, REPLAY_DRAFT) == 200)
            page.locator(".r-stale-line").wait_for(timeout=10000)
            h.check(area, "a draft begun after the replay marks it out of date, and says which", "Out of date. A draft was started after this replay." in replay_text(page, ".r-stale-line"), replay_text(page, ".r-stale-line"))
            h.check(area, "the old result stays, and Run replay is the primary action", page.locator(".r-stale .r-sentence").count() == 1 and "btn-primary" in page.get_by_role("button", name="Run replay").get_attribute("class"))
            page.get_by_role("button", name="Run replay").click()
            page.locator(".r-bystep thead th", has_text="Draft").wait_for(timeout=30000)
            page.locator(".r-seg").wait_for()
            h.check(area, "the sentence reads wouldSendTotal of the draft and of the running config", replay_text(page, ".r-sentence") == "Draft would send 6 messages. Running would send 6 messages.", replay_text(page, ".r-sentence"))
            h.check(area, "a current result is not out of date", page.locator(".r-stale-line").count() == 0)
            heads = page.locator(".r-bystep thead th").all_inner_texts()
            h.check(area, "totals by step: Step, Running, Draft, Change", heads == ["Step", "Running", "Draft", "Change"], str(heads))

            table = page.locator(".r-bystep tbody tr")
            by = {}
            for r in table.all():
                # A step's captions are the row under it; they are read with the step.
                if r.get_attribute("class") == "r-captionrow":
                    by[last + " " + r.inner_text()] = by.pop(last) + " " + r.inner_text()
                    last = last + " " + r.inner_text()
                else:
                    last = r.locator("th").inner_text()
                    by[last] = r.inner_text()
            text_of = lambda key: next((v for k, v in by.items() if key in k), "")
            h.check(area, "the distance step shows Not checked and says why", "1 not checked" in text_of("Closer than") and "Not checked: the recording holds no lookup result" in text_of("Closer than"), text_of("Closer than"))
            h.check(area, "the annotator step shows Skipped for some and says why", "Skipped for some" in text_of("Position from tar1090") and "No recorded result matches this lookup" in text_of("Position from tar1090"), text_of("Position from tar1090"))
            h.check(area, "the text length step shows the change in words and a sign", "\u22121 fewer" in text_of("Text length at least") or "-1 fewer" in text_of("Text length at least"), text_of("Text length at least"))
            h.check(area, "the distance step shows the change in words and a sign", "+1 more" in text_of("Closer than"), text_of("Closer than"))
            h.check(area, "a step with no change says so", "No change" in text_of("Webhook"), text_of("Webhook"))
            ids = [t.get_attribute("data-step") for t in page.locator(".r-bystep tbody th[data-step]").all()]
            h.check(area, "the by-step rows are the steps, matched by their ids, in the draft's order", ids == ["s1", "s2", "s3", "s4"], str(ids))
            # The by-step names are the Pipeline page's, which names the same steps in its list.
            named = [t.inner_text() for t in page.locator(".r-bystep tbody th[data-step] .r-title").all()]
            # Read in a page of its own: the Replay results are drawn only after a Run and a reload would lose them.
            steps_page = page.context.new_page()
            steps_page.goto(rep.base + "/pipeline")
            steps_page.wait_for_selector(".ui-steps .ui-step")
            listed = steps_page.locator(".ui-step-title").all_inner_texts()
            steps_page.close()
            h.check(area, "the by-step names equal the Pipeline list's names for the same steps", bool(named) and named == listed, f"{named} against {listed}")

            # The filters, with counts, by keyboard.
            counts = {r.get_attribute("value"): page.locator(f'.r-seg label:has(input[value="{r.get_attribute("value")}"]) .r-segn').inner_text() for r in page.locator(".r-seg input").all()}
            h.check(area, "the filters carry their counts", counts == {"newly": "1", "nolonger": "1", "same": "7", "all": "9"}, str(counts))
            h.check(area, "the page opens on Newly sent", page.locator('.r-seg input[value="newly"]').is_checked())
            page.wait_for_selector(".r-table tbody tr[data-id]")
            tails = lambda: [r.locator(".ui-tail").inner_text() for r in page.locator(".r-table tbody tr[data-id]").all()]
            h.check(area, "Newly sent lists the message the draft now sends", tails() == ["N00004"], str(tails()))
            page.locator('.r-seg input[value="newly"]').focus()
            page.keyboard.press("ArrowRight")
            poll(lambda: tails() == ["N00003"])
            h.check(area, "the arrow key moves to No longer sent, which lists the message the draft stops sending", tails() == ["N00003"], str(tails()))
            page.keyboard.press("ArrowRight")
            poll(lambda: len(tails()) == 7)
            h.check(area, "Same lists seven messages", len(tails()) == 7, str(tails()))
            page.keyboard.press("ArrowRight")
            poll(lambda: len(tails()) == 9)
            h.check(area, "All lists nine", len(tails()) == 9)
            # Back to Newly sent, then Tab to its row and open it with Enter: both traces.
            page.locator('.r-seg input[value="all"]').focus()
            for _ in range(3):
                page.keyboard.press("ArrowLeft")
            poll(lambda: len(tails()) == 1)
            landed = False
            for _ in range(6):
                page.keyboard.press("Tab")
                if page.evaluate("document.activeElement.classList.contains('ui-rowbtn')"):
                    landed = True
                    break
            h.check(area, "Tab from the filter reaches the first row", landed)
            page.keyboard.press("Enter")
            page.locator(".ui-table-detail").wait_for()
            h.check(area, "Enter opens the row in place", page.locator(".r-table tr[data-expanded] .ui-rowbtn").get_attribute("aria-expanded") == "true")
            heads = page.locator(".ui-table-detail h3").all_inner_texts()
            h.check(area, "an open row shows both traces, Running and Draft", "Running trace" in heads and "Draft trace" in heads, str(heads))
            running_marks = page.locator(".ui-table-detail .a-col-run.a-tracehead .mark").first.inner_text()
            draft_marks = page.locator(".ui-table-detail .a-col-draft.a-tracehead").inner_text()
            h.check(area, "the running trace says Filtered, the draft trace Newly sent", "Filtered" in running_marks and "Newly sent" in draft_marks, f"{running_marks} / {draft_marks}")
            h.check(area, "the open row's text is the made-up text, as text", "GATE B12 OK" in page.locator(".ui-table-detail .strip").first.inner_text())
            page.keyboard.press("Enter")
            h.check(area, "Enter closes it again", page.locator(".ui-table-detail").count() == 0)
            # A message from a ground station.
            page.locator('.r-seg input[value="all"]').check()
            poll(lambda: len(tails()) == 9)
            page.locator(".r-table tbody tr", has_text="N00008").locator(".ui-rowbtn").click()
            h.check(area, "a message from a ground station says so", "From ground station" in page.locator(".ui-table-detail .ui-facts").inner_text(), page.locator(".ui-table-detail .ui-facts").inner_text())
            page.locator(".r-table tbody tr", has_text="N00008").locator(".ui-rowbtn").click()
            page.locator('.r-seg input[value="newly"]').check()
            poll(lambda: len(tails()) == 1)
            watch_new = watch.console[before:]
            h.check(area, "the flow ran without a console error", not watch_new, "; ".join(watch_new[:3]))
            h.audit(area, page, watch, "replay finished desktop light (the flow page)", False, before)
            h.shot(page, "replay-flow-finished")

        # ---- The finished state, in every theme and size, with the changed row open ----
        with rep.context() as (ctx, _):
            _, found = rep.api(ctx, "/api/replay/rows?change=newly")
            newly_id = found["rows"][0]["id"]
        with rep.visit(area, f"/replay?msg={newly_id}", "replay-finished") as opened:
            for o in opened:
                o.page.locator(".r-sentence").wait_for(timeout=30000)
                o.page.locator(".ui-table-detail").wait_for()
                o.check("the sentence names both configs", replay_text(o.page, ".r-sentence").startswith("Draft would send"))
                o.check("?msg= opens that row", o.page.locator(".r-table tr[data-expanded]").get_attribute("data-id") == newly_id)
                o.check("the replay's time is in the set zone with UTC in brackets", "UTC)" in o.page.locator(".r-ran").inner_text(), o.page.locator(".r-ran").inner_text())
                if o.phone:
                    o.check("on a phone the draft trace is behind 'Show draft trace'", o.page.get_by_text("Show draft trace").count() == 1)
                # The row's disclosure: a button that says what it opens, by keyboard, with the focus kept.
                btn = o.page.locator(".r-table tr[data-id] .ui-rowbtn[aria-expanded=true]")
                controls = btn.get_attribute("aria-controls")
                o.check("an open row's button says it is expanded and names what it controls",
                        btn.count() == 1 and bool(controls) and o.page.locator(f"[id='{controls}']").count() == 1, str(controls))
                closed = o.page.locator(".r-table tr[data-id] .ui-rowbtn[aria-expanded=false]")
                o.check("a closed row's button says it is not expanded, and controls nothing yet",
                        closed.count() == 0 or closed.first.get_attribute("aria-controls") is None)
                btn.focus()
                o.page.keyboard.press("Space")
                o.check("Space closes the open row and keeps the focus on its button",
                        o.page.locator(".ui-table-detail").count() == 0 and o.page.evaluate("document.activeElement.classList.contains('ui-rowbtn')"))
                o.page.keyboard.press("Enter")
                o.page.locator(".ui-table-detail").wait_for()
                o.check("Enter opens it again with the focus kept", o.page.evaluate("document.activeElement.classList.contains('ui-rowbtn')") and o.page.locator(".r-table tr[data-id] .ui-rowbtn[aria-expanded=true]").count() == 1)
                region = o.page.get_by_role("region", name="Totals by step")
                o.check("the comparison table is in its own labelled region, which the keyboard reaches",
                        region.count() == 1 and region.get_attribute("tabindex") == "0" and region.locator("table").count() == 1)
                totals = o.page.locator(".r-bystep").inner_text()
                o.check("the change is in signed words, and no change says so", re.search(r"[+\u2212-]\d+ (more|fewer)", totals) is not None and "No change" in totals, totals)
                o.audit()

        # ---- Progress, Stop, and the previous result kept ----
        # The replay is held open by a recording the check sizes from the rate the program itself reports for two replays
        # it has just made (the helper's start cost left out); that it was still running at Stop is read from its status.
        with rep.context() as (api_ctx, _):
            held = hold_recording(rep, api_ctx)
        h.check(area, "the made-up recording holds a replay open long enough to be seen and stopped",
                held["seconds"] >= MIN_HOLD_SECONDS, f"{held['lines']} lines at {held['rate']:.0f} lines a second hold a replay for {held['seconds']:.1f} s; at least {MIN_HOLD_SECONDS} s are needed")
        with rep.context("light", "desktop") as (ctx, watch):
            page = ctx.new_page()
            before = len(watch.console)
            page.goto(rep.base + "/replay")
            page.locator(".r-sentence").wait_for(timeout=30000)
            previous_text = replay_text(page, ".r-sentence")
            # If the read after Stop fails, the page says so and does not keep a progress block it cannot trust.
            page.get_by_role("button", name="Run replay").click()
            page.locator("progress").wait_for(timeout=10000)
            page.route("**/api/replay", lambda route: route.abort() if route.request.method == "GET" else route.continue_())
            page.get_by_role("button", name="Stop replay").click()
            page.get_by_text("The replay may have stopped; the program did not answer.").wait_for(timeout=15000)
            said = page.get_by_text("The replay may have stopped; the program did not answer.").count() == 1
            page.unroute("**/api/replay")
            page.locator(".r-note", has_text="Stopped. The previous result is shown.").wait_for(timeout=15000)
            h.check(area, "when the read after Stop fails the page says the replay may have stopped, once, and then catches up", said and page.locator("progress").count() == 0)
            before = len(watch.console)  # the refused read above is a made-up failure the browser logs
            posted = []
            page.on("request", lambda r: posted.append(r.url) if r.method == "POST" and r.url.endswith("/api/replay") else None)
            page.get_by_role("button", name="Run replay").dblclick()
            page.locator("progress").wait_for(timeout=10000)
            poll(lambda: page.evaluate("() => /Replaying [\\d,]+ of [\\d,]+ lines/.test((document.querySelector('.ui-progress-text') || {}).innerText || '')"), 30)
            # What a running page shows, read at once: the program holds the replay open, so nothing here is a race.
            facts = page.evaluate("""() => {
                const bar = document.querySelector('progress');
                const words = document.querySelector('.ui-progress-text');
                const labelled = bar && bar.getAttribute('aria-labelledby');
                const button = (name) => [...document.querySelectorAll('button')].find((b) => b.textContent.trim() === name);
                return {
                    bars: document.querySelectorAll('progress').length, max: bar && bar.getAttribute('max'), words: words ? words.innerText : '',
                    labelledBy: labelled && document.getElementById(labelled) ? document.getElementById(labelled).innerText : null,
                    live: document.querySelectorAll('.r-progress [aria-live], .r-progress [role=status]').length,
                    runOff: button('Run replay').disabled, stopOn: !button('Stop replay').disabled,
                    previousLabel: document.querySelector('.ui-previous .ui-previous-label') ? document.querySelector('.ui-previous .ui-previous-label').innerText : '',
                    previousBody: document.querySelector('.ui-previous-body') ? document.querySelector('.ui-previous-body').innerText : '',
                };
            }""")
            h.check(area, "a double click sends one replay, not two", len(posted) == 1, str(len(posted)))
            h.check(area, "a run shows a native progress element with the count in words", facts["bars"] == 1 and bool(re.search(r"Replaying [\d,]+ of [\d,]+ lines|Starting the replay", facts["words"])), facts["words"])
            h.check(area, "the progress element has a maximum", (facts["max"] or "0") not in ("", "0", "1"), str(facts["max"]))
            h.check(area, "the progress element is labelled by the visible count", bool(facts["labelledBy"]) and "lines" in facts["labelledBy"] or facts["labelledBy"] == "Starting the replay", str(facts["labelledBy"]))
            h.check(area, "the count is not a live region (it moves every second); only the start and the end are said", facts["live"] == 0)
            h.check(area, "while it runs Run replay is off and Stop is on", facts["runOff"] and facts["stopOn"])
            h.check(area, "while it runs the previous result is kept, dimmed and called the previous result", facts["previousLabel"] == "Previous result" and previous_text in facts["previousBody"])
            h.shot(page, "replay-running")
            # Stop. The program answers, and the check asserts what the program says and what the page then shows.
            # What the program says of the held replay at this moment: it is still running, some seconds after it began,
            # and has not read all its lines. This is what the hold is judged by, not the sizing.
            _, live = rep.api(ctx, "/api/replay")
            began = datetime.fromisoformat(live["job"]["startedAt"].replace("Z", "+00:00"))
            running_for = (datetime.now(timezone.utc) - began).total_seconds()
            h.check(area, "the held replay was still running when Stop was pressed, by the program's own status",
                    live["job"]["state"] == "running" and live["job"]["done"]["running"] < live["job"]["total"],
                    f"{live['job']['state']}, {live['job']['done']['running']} of {live['job']['total']} lines, {running_for:.1f} s after it began")
            answers = []
            page.on("response", lambda r: answers.append(r.status) if r.request.method == "DELETE" and r.url.endswith("/api/replay") else None)
            page.get_by_role("button", name="Stop replay").click()
            page.locator(".r-note", has_text="Stopped. The previous result is shown.").wait_for(timeout=15000)
            _, job = rep.api(ctx, "/api/replay")
            h.check(area, "the program answered Stop with 'no content' and says the job is stopped", answers == [204] and job["job"]["state"] == "stopped", f"{answers} {job['job']['state']}")
            h.audit(area, page, watch, "replay stopped desktop light", False, before)
            h.check(area, "Stop keeps the previous result, and says it is the previous one", replay_text(page, ".r-sentence") == previous_text and page.locator("progress").count() == 0)
            h.check(area, "after Stop the focus is on Run replay", page.evaluate("document.activeElement.textContent.trim()") == "Run replay")
            h.check(area, "after Stop the rows of the kept result are still there", page.locator(".r-table tbody tr[data-id]").count() >= 1)
            h.check(area, "a stopped replay does not say that nothing was stopped", page.locator(".r-nostop").count() == 0)
            h.shot(page, "replay-stopped")

        replay_layout(h, rep, area)

        # Stop with the event stream cut: the page learns of the end from the answers alone, whichever comes first.
        with rep.context("light", "desktop") as (ctx, _):
            page = ctx.new_page()
            page.route("**/api/events", lambda route: route.abort())
            page.goto(rep.base + "/replay")
            page.locator(".r-sentence").wait_for(timeout=30000)
            page.get_by_role("button", name="Run replay").click()
            page.locator("progress").wait_for(timeout=10000)
            page.get_by_role("button", name="Stop replay").click()
            h.check(area, "with no event stream Stop still ends in the stopped state, from the answers alone",
                    appears(page.locator(".r-note", has_text="Stopped. The previous result is shown."), 15000) and page.locator("progress").count() == 0)

        # The program's own sentence for a Stop it refused is not overwritten by the page's "may have stopped".
        with rep.context("light", "desktop") as (ctx, _):
            page = ctx.new_page()
            page.goto(rep.base + "/replay")
            page.locator(".r-sentence").wait_for(timeout=30000)
            page.get_by_role("button", name="Run replay").click()
            page.locator("progress").wait_for(timeout=10000)
            page.route("**/api/replay", lambda route: route.fulfill(status=500, content_type="application/json", body=json.dumps({"error": "internal", "message": "The program could not stop the replay."})) if route.request.method == "DELETE" else route.abort())
            page.get_by_role("button", name="Stop replay").click()
            page.get_by_text("The program could not stop the replay.").wait_for(timeout=15000)
            h.check(area, "when the program refuses Stop and the read fails too, its sentence stays and the unsure one is not added",
                    page.get_by_text("The program could not stop the replay.").count() == 1 and page.get_by_text("The replay may have stopped").count() == 0)
            page.unroute("**/api/replay")
            page.reload()
            page.get_by_role("button", name="Stop replay").click()
            page.locator(".r-note", has_text="Stopped. The previous result is shown.").wait_for(timeout=15000)

        # Two Stops in a row: the first is refused, the second goes through. The first one's refusal is not left beside
        # the second one's "Stopped."
        with rep.context("light", "desktop") as (ctx, _):
            page = ctx.new_page()
            page.goto(rep.base + "/replay")
            page.locator(".r-sentence").wait_for(timeout=30000)
            page.get_by_role("button", name="Run replay").click()
            page.locator("progress").wait_for(timeout=10000)
            refused = "The program could not stop the replay."
            page.route("**/api/replay", lambda route: route.fulfill(status=500, content_type="application/json", body=json.dumps({"error": "internal", "message": refused})) if route.request.method == "DELETE" else route.fallback())
            page.get_by_role("button", name="Stop replay").click()
            first = appears(page.get_by_text(refused), 15000)
            page.unroute("**/api/replay")
            page.get_by_role("button", name="Stop replay").click()
            page.locator(".r-note", has_text="Stopped. The previous result is shown.").wait_for(timeout=15000)
            h.check(area, "after a refused Stop and a second Stop that works the page says Stopped and no longer shows the refusal",
                    first and page.get_by_text(refused).count() == 0 and page.locator("progress").count() == 0)

        # Stop pressed after the replay ended by itself. This case needs a replay that ends in moments, so it sets up its
        # own short recording: the long one is taken away and the program is asked to count the nine made-up lines again.
        os.remove(rep.program.folder / "recording" / f"raw-{10:012d}.jsonl")
        with rep.context() as (api_ctx, _):
            short = poll(lambda: rep.api(api_ctx, "/api/status")[1]["recording"]["lines"] == 9, 30)
        h.check(area, "the recording is the nine made-up lines again, so a replay ends at once", short)
        # The page is given the answers of the moment before the end (the
        # start answer and the status say running) and the event stream is cut, so that it still shows Stop; the program
        # tells the truth to Stop and to the read after it: not running, and a finished job with its result.
        with rep.context() as (api_ctx, _):
            with rep.context("light", "desktop") as (ctx, _):
                page = ctx.new_page()
                page.route("**/api/events", lambda route: route.abort())
                late = {}

                def replay_route(route):
                    if route.request.method == "DELETE":
                        late.clear()  # from here on the page is told what the program says
                        return route.continue_()
                    if route.request.method != "POST":
                        return route.fallback()
                    response = route.fetch()
                    job = response.json()["replay"]
                    # The page is told of the start only once the program has ended the job by itself.
                    poll(lambda: rep.api(api_ctx, "/api/replay")[1]["job"]["state"] != "running", 60)
                    late.update(job)  # before the answer, so that no status the page reads says anything else
                    route.fulfill(response=response)

                def status_late(route):
                    response = route.fetch()
                    body = response.json()
                    if late:
                        body["replay"] = {**late, "state": "running"}
                    return route.fulfill(response=response, body=json.dumps(body), content_type="application/json")

                page.route("**/api/replay", replay_route)
                page.route("**/api/status", status_late)
                page.goto(rep.base + "/replay")
                page.locator(".r-sentence").wait_for(timeout=30000)
                answers = []
                page.on("response", lambda r: answers.append((r.status, r.url.rsplit("/api/", 1)[-1])) if r.request.method == "DELETE" else None)
                page.get_by_role("button", name="Run replay").click()
                if not need(h, area, "the page shows Stop for the replay the program has already ended", page.get_by_role("button", name="Stop replay"), 70000):
                    raise RuntimeError("the late-Stop case could not set itself up")
                # Only the start answer and the status were old; Stop and the read after it reach the program.
                page.get_by_role("button", name="Stop replay").click()
                page.locator(".r-nostop").wait_for(timeout=15000)
                _, job = rep.api(api_ctx, "/api/replay")
                h.check(area, "the program answered Stop with 'not running' and says the job is done", [a[0] for a in answers] == [404] and job["job"]["state"] == "done", f"{answers} {job['job']['state']}")
                h.check(area, "a Stop that came after the end says nothing was stopped and shows the finished result",
                        "nothing was stopped" in replay_text(page, ".r-nostop") and page.locator(".r-sentence").count() == 1 and page.locator("progress").count() == 0
                        and page.locator(".r-note", has_text="Stopped. The previous").count() == 0,
                        f"{replay_text(page, '.r-nostop')!r} sentences {page.locator('.r-sentence').count()} bars {page.locator('progress').count()} stopped {page.locator('.r-note', has_text='Stopped. The previous').count()}")
                h.check(area, "after a Stop that came too late the focus is on Run replay", page.evaluate("document.activeElement.textContent.trim()") == "Run replay")
                h.check(area, "the finished replay's result is the program's, not the earlier one", replay_text(page, ".r-ran").startswith("Replayed"), replay_text(page, ".r-ran"))

        # Stop answered "not running" while the page was still told the job runs, and the end then reaches the page by the
        # event stream (held back until Stop and the read after it are answered; on a slow computer it may still tell of the
        # run before it tells of the end): the finished result still comes with the sentence that nothing was stopped. Needs
        # the short recording set up above.
        with rep.context("light", "desktop") as (ctx, _):
            page = ctx.new_page()
            held_streams = []
            page.route("**/api/events", lambda route: held_streams.append(route))
            asked = {"stop": False, "told": False}

            def stop_route(route):
                if route.request.method == "DELETE":
                    asked["stop"] = True
                    return route.fulfill(status=404, content_type="application/json", body=json.dumps({"error": "not_running"}))
                if route.request.method == "GET" and asked["stop"]:
                    # The one read after Stop still says running.
                    asked["stop"] = False
                    response = route.fetch()
                    body = response.json()
                    body["job"] = {**body["job"], "state": "running"}
                    route.fulfill(response=response, body=json.dumps(body), content_type="application/json")
                    asked["told"] = True
                    return None
                return route.fallback()

            page.route("**/api/replay", stop_route)
            page.goto(rep.base + "/replay")
            page.locator(".r-sentence").wait_for(timeout=30000)
            page.get_by_role("button", name="Run replay").click()
            if need(h, area, "the page shows Stop while the event stream is held back", page.get_by_role("button", name="Stop replay"), 15000):
                page.get_by_role("button", name="Stop replay").click()
                # The routes above are answered only while Playwright is asked something: page.evaluate lets them run.
                answered = poll(lambda: page.evaluate("true") and asked["told"], 15)
                h.check(area, "Stop answered not running and the read after it said running: the page shows no note yet",
                        answered and page.locator(".r-nostop").count() == 0 and page.locator("progress").count() == 1)
                for route in held_streams:
                    route.continue_()
                h.check(area, "when the end arrives by the event stream the finished result says nothing was stopped",
                        appears(page.locator(".r-nostop"), 20000) and page.locator("progress").count() == 0 and page.locator(".r-sentence").count() == 1)

        # ---- A request fails: the focus is on the control that failed, which is on again, with its reason tied to it ----
        with rep.context() as (api_ctx, _):
            bulk_segment(rep.program.folder, 10, 200)
            replay_to_end(rep, api_ctx)
        os.remove(rep.program.folder / "recording" / f"raw-{10:012d}.jsonl")
        focus_on = """(sel) => { const a = document.activeElement; return !!a && !!a.closest && !!a.closest(sel); }"""
        with rep.context("light", "desktop") as (ctx, _):
            page = ctx.new_page()
            page.goto(rep.base + "/replay")
            more = page.locator("button[data-fk=more]")
            more.wait_for(timeout=30000)
            page.route(re.compile(r"/api/replay/rows\?.*offset=50"), lambda route: route.abort())
            more.click()
            page.locator(".r-moreerr").wait_for(timeout=15000)
            tied = page.evaluate("() => { const b = document.querySelector('button[data-fk=more]'); const n = document.querySelector('.r-moreerr'); return { on: document.activeElement === b, enabled: !b.disabled, tied: b.getAttribute('aria-describedby') === n.id, id: n.id, text: b.textContent }; }")
            h.check(area, "after a failed Show more the focus is on Show more, which is on again, with the error tied to it", tied["on"] and tied["enabled"] and tied["tied"] and tied["text"].startswith("Show"), str(tied))
            page.locator(".r-moreerr button").click()
            poll(lambda: page.evaluate("(id) => { const n = document.querySelector('.r-moreerr'); return !!n && n.id !== id; }", tied["id"]), 15)
            again = page.evaluate("""() => {
                const b = document.querySelector('button[data-fk=more]'); const n = document.querySelector('.r-moreerr');
                const d = b.getAttribute('aria-describedby');
                return { onTryAgain: !!n && document.activeElement === n.querySelector('button'), describesAPresentNotice: !d || !!document.getElementById(d), tied: !!n && d === n.id };
            }""")
            h.check(area, "after a failed Try again under the rows the focus is on the new Try again, and Show more points at the new error, not a removed one", all(again.values()), str(again))
            page.unroute(re.compile(r"/api/replay/rows\?.*offset=50"))
            page.locator(".r-moreerr button").click()
            poll(lambda: page.locator(".r-table tbody tr[data-id]").count() > 50, 15)
            h.check(area, "a Try again that works loads the rows and clears the error", page.locator(".r-moreerr").count() == 0 and page.locator(".r-table tbody tr[data-id]").count() > 50)

        with rep.context("light", "desktop") as (ctx, _):
            page = ctx.new_page()
            page.route(re.compile(r"/api/replay/rows"), lambda route: route.abort())
            page.goto(rep.base + "/replay")
            page.locator(".r-rowserr button").wait_for(timeout=30000)
            page.evaluate("() => { window.__old = document.querySelector('.r-rowserr button'); }")
            page.locator(".r-rowserr button").click()
            poll(lambda: page.evaluate("() => { const b = document.querySelector('.r-rowserr button'); return !!b && b !== window.__old; }"), 15)
            h.check(area, "after the rows fail to load again the focus is on the new Try again", page.evaluate(focus_on, ".r-rowserr"))

        with rep.context("light", "desktop") as (ctx, _):
            page = ctx.new_page()
            page.route("**/api/replay", lambda route: route.abort() if route.request.method == "GET" else route.fallback())
            page.goto(rep.base + "/replay")
            page.get_by_role("button", name="Try again").wait_for(timeout=30000)
            page.evaluate("() => { window.__old = [...document.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Try again'); }")
            page.get_by_role("button", name="Try again").click()
            poll(lambda: page.evaluate("() => { const b = [...document.querySelectorAll('button')].find((x) => x.textContent.trim() === 'Try again'); return !!b && b !== window.__old; }"), 20)
            h.check(area, "after the page fails to load again the focus is on the new Try again", page.evaluate(focus_on, ".notice"))

        with rep.context("light", "desktop") as (ctx, _):
            page = ctx.new_page()
            page.goto(rep.base + "/replay")
            page.locator(".r-sentence").wait_for(timeout=30000)
            seen = {}

            def refuse_start(route):
                if route.request.method != "POST":
                    return route.fallback()
                # The button is busy from the click: it is off and says so before the program has answered.
                seen.update(page.evaluate("() => { const b = document.querySelector('button[data-fk=run]'); return { off: b.disabled, busy: b.getAttribute('aria-busy') }; }"))
                return route.fulfill(status=409, content_type="application/json", body=json.dumps({"error": "busy", "message": "no"}))

            page.route("**/api/replay", refuse_start)
            page.get_by_role("button", name="Run replay").click()
            page.get_by_text("The program is busy with another job").wait_for(timeout=15000)
            h.check(area, "Run replay is busy from the click", seen.get("off") is True and seen.get("busy") == "true", str(seen))
            tied = page.evaluate("() => { const b = document.querySelector('button[data-fk=run]'); const n = document.querySelector('.r-controls ~ .notice'); return { on: document.activeElement === b, enabled: !b.disabled, busy: b.getAttribute('aria-busy'), tied: !!n && b.getAttribute('aria-describedby') === n.id }; }")
            h.check(area, "after a refused Run replay the focus is on Run replay, which is on again, with the reason tied to it", tied["on"] and tied["enabled"] and tied["busy"] is None and tied["tied"], str(tied))

        # One time when the first and the last line were received at the same moment, both when they were not.
        one = None
        try:
            (h.tmp / "replayone" / "recording").mkdir(parents=True)
            moment = 1766408400
            with open(h.tmp / "replayone" / "recording" / "raw-000000000001.jsonl", "w", encoding="utf-8", newline="\n") as out:
                for i in range(3):
                    out.write(json.dumps({"timestamp": moment, "station_id": "TEST-STATION", "mode": "2", "label": "H1", "block_id": "3", "tail": f"N0010{i}", "flight": f"XX001{i}", "msgno": f"M0{i}A", "text": "ON STAND 14 GATE B7 PAX 112"}, separators=(",", ":")) + "\n")
            one = second_harness(h, "replayone", text)
            with one.context("light", "desktop") as (ctx, _):
                page = ctx.new_page()
                poll(lambda: one.api(ctx, "/api/status")[1]["recording"]["lines"] == 3, 20)
                page.goto(one.base + "/replay")
                page.get_by_role("button", name="Run replay").wait_for()
                source = page.locator(".r-source")
                h.check(area, "lines received at the same moment give one time on the source line", source.locator(".ui-time").count() == 1 and "from" not in source.inner_text(), source.inner_text())
                page.get_by_role("button", name="Run replay").click()
                page.locator(".r-sentence").wait_for(timeout=30000)
                source = page.locator(".r-source")
                h.check(area, "a result from lines received at the same moment gives one time on the source line", "3 lines" in source.inner_text() and source.locator(".ui-time").count() == 1 and "from" not in source.inner_text(), source.inner_text())
            with rep.context("light", "desktop") as (ctx, _):
                page = ctx.new_page()
                page.goto(rep.base + "/replay")
                page.locator(".r-sentence").wait_for(timeout=30000)
                h.check(area, "lines received at different moments give both times", page.locator(".r-source .ui-time").count() == 2 and "from" in page.locator(".r-source").inner_text(), page.locator(".r-source").inner_text())
        finally:
            if one:
                one.program.stop()

        # ---- A draft edit marks the result out of date ----
        with rep.context() as (ctx, _):
            h.check(area, "a draft edit is accepted", draft_ops(rep, ctx, [{"op": "set", "path": ["Steps", 0, "Filter", "Builtin", "MinTextLength"], "value": 9}]) == 200)
        with rep.visit(area, "/replay", "replay-outofdate") as opened:
            for o in opened:
                o.page.locator(".r-stale-line").wait_for(timeout=30000)
                o.check("the result is out of date because the draft changed", "Out of date. The draft changed after this replay." in replay_text(o.page, ".r-stale-line"), replay_text(o.page, ".r-stale-line"))
                o.check("the old result stays, in the muted colour", o.page.locator(".r-stale .r-sentence").count() == 1)
                o.check("Run replay is the primary action of an out-of-date result", "btn-primary" in o.page.get_by_role("button", name="Run replay").get_attribute("class"))
                o.audit()

        # ---- Recording off, and on but empty ----
        with off.visit(area, "/replay", "replay-off") as opened:
            for o in opened:
                o.page.get_by_role("heading", name="Recording is off").wait_for()
                o.check("recording off shows Turn on recording as the one primary action", o.page.get_by_role("button", name="Turn on recording").count() == 1 and o.page.locator(".btn-primary").count() == 1)
                o.check("there is no Run replay button without traffic", o.page.get_by_role("button", name="Run replay").count() == 0)
                o.audit()
        with off.context("light", "desktop") as (ctx, watch):
            page = ctx.new_page()
            before = len(watch.console)
            page.goto(off.base + "/replay")
            page.get_by_role("button", name="Turn on recording").wait_for()
            # A refusal is told in words, and the button stays.
            page.route("**/api/draft/ops", lambda route: route.fulfill(status=409, content_type="application/json", body=json.dumps({"error": "readonly", "message": "no", "reason": "the config folder cannot be written"})))
            page.get_by_role("button", name="Turn on recording").click()
            page.get_by_text("The config cannot be changed here (the config folder cannot be written)").wait_for()
            h.check(area, "a read-only config refuses Turn on recording in words", page.get_by_role("button", name="Turn on recording").count() == 1)
            tied = page.evaluate("() => { const b = document.querySelector('button[data-fk=turnon]'); const n = document.querySelector('.r-body > .notice'); return { on: document.activeElement === b, enabled: !b.disabled, tied: !!n && b.getAttribute('aria-describedby') === n.id }; }")
            h.check(area, "after a refused Turn on recording the focus is on the button, which is on again, with the refusal tied to it", all(tied.values()), str(tied))
            page.route("**/api/draft/ops", lambda route: route.fulfill(status=409, content_type="application/json", body=json.dumps({"error": "busy", "message": "no"})))
            page.get_by_role("button", name="Turn on recording").click()
            page.get_by_text("The program is busy with another job").wait_for()
            h.check(area, "a busy program refuses Turn on recording in words, and the button is usable again",
                    page.get_by_text("The program is busy with another job").count() == 1 and page.get_by_role("button", name="Turn on recording").is_enabled())
            # A draft changed elsewhere, and the page cannot read it again either: still words, and the button works.
            page.route("**/api/draft/ops", lambda route: route.fulfill(status=409, content_type="application/json", body=json.dumps({"error": "rev", "message": "no"})))
            page.route("**/api/config", lambda route: route.abort())
            page.get_by_role("button", name="Turn on recording").click()
            page.get_by_text("The draft could not be read again either.").wait_for()
            h.check(area, "when the draft cannot be read again after a refusal the button is not left disabled", page.get_by_role("button", name="Turn on recording").is_enabled())
            page.unroute("**/api/config")
            page.unroute("**/api/draft/ops")
            before = len(watch.console)  # the two refusals above are made-up answers the browser logs
            page.get_by_role("button", name="Turn on recording").click()
            page.get_by_text("Recording is turned on in the draft and takes effect when the draft is applied.").wait_for()
            link = page.get_by_role("link", name="Open Pipeline")
            h.check(area, "after Turn on recording the focus goes to the Open Pipeline link", page.evaluate("document.activeElement.textContent.trim()") == "Open Pipeline")
            h.check(area, "it says recording is on in the draft, takes effect at Apply, and links to Pipeline", link.get_attribute("href") == "/pipeline")
            _, config = off.api(ctx, "/api/config")
            sent = config["draft"] and config["draft"]["effective"]["ACARSProcessorSettings"]["Recording"]["KeepMegabytes"]
            h.check(area, "Turn on recording was one draft change of the Recording setting", bool(sent) and len(config["draft"]["changes"]) == 1, str(config["draft"] and config["draft"]["changes"]))
            h.audit(area, page, watch, "replay recording waits for apply desktop light", False, before)
            h.shot(page, "replay-off-turned-on")
        with empty_h.visit(area, "/replay", "replay-empty") as opened:
            for o in opened:
                o.page.get_by_role("heading", name="No recorded traffic yet").wait_for()
                o.check("recording on but empty says so, with one action", o.page.locator(".btn-primary, .empty .btn").count() == 1 and "nothing has been recorded yet" in o.page.locator(".empty").inner_text())
                o.audit()

        # ---- Recording off, with lines kept: Run replay is the action, and the page says how things stand ----
        # No routing: the program started over a config with recording off and a recording folder that holds the made-up
        # recording, and says so in its own status (recording.enabled false, with the lines and bytes it keeps).
        with kept.context() as (ctx, _):
            ok = poll(lambda: kept.api(ctx, "/api/status")[1]["recording"]["lines"] == 9, 20)
            _, status = kept.api(ctx, "/api/status")
            h.check(area, "the program says recording is off and that it keeps the nine made-up lines",
                    ok and status["recording"]["enabled"] is False and status["recording"]["bytes"] > 0, str(status["recording"]))
        with kept.visit(area, "/replay", "replay-kept") as opened:
            for o in opened:
                o.page.get_by_role("button", name="Run replay").wait_for()
                note = o.page.locator(".r-recoff").inner_text()
                o.check("recording off with lines kept says so and says how much is kept", "Recording is off" in note and "9 lines are kept" in note, note)
                o.check("Run replay is the action and Turn on recording is not offered",
                        o.page.get_by_role("button", name="Run replay").is_enabled() and o.page.get_by_role("button", name="Turn on recording").count() == 0)
                source = o.page.locator(".r-source").inner_text()
                o.check("the source line has the span from the program's own fields", "9 lines" in source and "UTC)" in source, source)
                o.audit()
        # A draft on that program: the sentence for a replay that has not been made names the draft only now.
        with kept.context() as (ctx, _):
            h.check(area, "a draft edit is accepted by the program with recording off", draft_ops(kept, ctx, [{"op": "set", "path": ["Steps", 0, "Filter", "Builtin", "MinTextLength"], "value": 9}]) == 200)
        with kept.context("light", "desktop") as (ctx, _):
            page = ctx.new_page()
            page.goto(kept.base + "/replay")
            page.get_by_text("Nothing has been replayed yet").wait_for()
            h.check(area, "with a draft the sentence says the lines go through the running config and the draft",
                    replay_text(page, ".r-none").endswith("through the running config and the draft."), replay_text(page, ".r-none"))

        # ---- 320 px, and no motion when it is asked for ----
        motion_check(h, area, rep, "/replay")
        with rep.context("light", (320, 700), reduced_motion="reduce") as (ctx, watch):
            page = ctx.new_page()
            before = len(watch.console)
            page.goto(rep.base + "/replay")
            page.locator(".r-sentence").wait_for(timeout=30000)
            page.wait_for_selector(".r-table tbody tr[data-id]")
            over = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
            h.check(area, "at 320 px the page does not scroll sideways", over <= 1, f"{over}px")
            h.audit(area, page, watch, "replay finished 320 px reduced motion", True, before)

        # ---- The program stops answering ----
        with rep.context("light", "desktop") as (ctx, watch):
            page = ctx.new_page()
            page.goto(rep.base + "/replay")
            page.locator(".r-sentence").wait_for(timeout=30000)
            page.wait_for_selector(".r-table tbody tr[data-id]")
            rep.program.stop()
            page.get_by_text("Program not answering").first.wait_for(timeout=15000)
            page.locator(".r-offline").wait_for(timeout=5000)
            h.check(area, "when the program stops answering Run replay is off, with the reason for a screen reader", page.get_by_role("button", name="Run replay").is_disabled() and "The program is not answering." in page.locator(".r-controls .visually-hidden").inner_text())
            h.check(area, "the last result stays, under the caption Last known", page.locator(".r-lastknown").inner_text() == "Last known" and page.locator(".r-sentence").count() == 1)
            drawn = page.evaluate("[...document.querySelectorAll('.r-result .mark > svg')].filter(e => getComputedStyle(e).display !== 'none').length")
            h.check(area, "no state mark is drawn while the program is not answering", drawn == 0, str(drawn))
            h.shot(page, "replay-offline")
    finally:
        for other in (rep, off, empty_h, kept):
            if other:
                other.program.stop()


MESSAGES_CONFIG = ROOT / "testdata" / "gui" / "messages.yaml"
FAIL_MARKER = "FAILME"  # in the text of a made-up message the made-up webhook refuses at once (400)


class FakeServices:
    """Two made-up web servers on free ports: an ADS-B list with one aircraft (so a message gets links), and a webhook
    that answers 400 to a message whose text holds FAIL_MARKER and 200 to the rest. While fail_lookup is set, the list
    answers 500 under /second, so the annotator that reads it fails."""

    def __init__(self):
        import threading
        from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

        services = self
        aircraft = json.dumps({"now": time.time(), "aircraft": [{"hex": "abc123", "r": "N00001", "flight": "XX0001", "lat": 35.7, "lon": 139.8, "seen_pos": 1.0}]}).encode()

        class Handler(BaseHTTPRequestHandler):
            def _answer(self, code, body=b"{}"):
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def do_GET(self):
                if self.path.startswith("/second") and services.fail_lookup:
                    self._answer(500)
                    return
                self._answer(200, aircraft if "aircraft.json" in self.path else b"{}")

            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                self._answer(400 if FAIL_MARKER.encode() in body else 200)

            def log_message(self, *args):
                pass

        self.servers = [ThreadingHTTPServer(("127.0.0.1", 0), Handler) for _ in range(2)]
        for server in self.servers:
            threading.Thread(target=server.serve_forever, daemon=True).start()
        self.tar, self.hook = (server.server_address[1] for server in self.servers)
        self.fail_lookup = True

    def stop(self):
        for server in self.servers:
            server.shutdown()
            server.server_close()

    def config(self, database=None, hook=None, timezone=None):
        """The made-up config. hook is a port to send to instead of the webhook: one nothing listens on makes a send that
        is worth trying again, which a program with a database holds back for its next start."""
        text = MESSAGES_CONFIG.read_text(encoding="utf-8")
        db = "" if database is None else f"  Database:\n    Enabled: true\n    SQLiteDatabasePath: '{database}'"
        zone = "" if timezone is None else f"  Timezone: {timezone}"
        for key, value in {"__TIMEZONE__": zone, "__DATABASE__": db, "__TAR__": self.tar, "__HOOK__": hook or self.hook}.items():
            text = text.replace(key, str(value))
        return "\n".join(line for line in text.split("\n") if line != "") + "\n"


def open_row(o, tail):
    """Opens the message with this tail from the list. On a phone the list is hidden while a message is open: Back first."""
    if o.phone and not o.page.locator(".m-list").is_visible():
        o.page.get_by_role("button", name="Messages").click()
    o.page.locator(".m-table tbody tr", has_text=tail).locator(".ui-rowbtn").click()


def poll(condition, seconds=8):
    """True once condition() is true, trying for a few seconds. For what a page does after a short delay."""
    deadline = time.time() + seconds
    while time.time() < deadline:
        if condition():
            return True
        time.sleep(0.1)
    return False


def acars_line(tail, flight, text, block="3", ago=0):
    """One made-up ACARS message in the decoder's JSON. A block id that starts with a letter is from a ground station.
    ago is how many seconds before now it was received."""
    return json.dumps({
        "timestamp": time.time() - ago, "station_id": "TEST-STATION", "channel": 1, "freq": 131.55, "level": -12.5, "error": 0,
        "mode": "2", "label": "H1", "block_id": block, "ack": False, "tail": tail, "flight": flight, "msgno": "M01A",
        "text": text, "assstat": "made up", "app": {"name": "made-up-decoder", "ver": "0.0"},
    })


def wait_for_sources(h, timeout=30):
    """Waits until every source the program reads is listening. A datagram sent before that is lost without a trace, and
    the check would wait for a message that was never received."""
    with h.context() as (ctx, _):
        deadline = time.time() + timeout
        states = []
        while time.time() < deadline:
            _, body = h.api(ctx, "/api/status")
            states = [s["state"] for s in body["sources"]]
            if states and all(state == "listening" for state in states):
                return
            time.sleep(0.2)
        raise RuntimeError(f"the program's sources are not listening: {states}")


def processed_total(page):
    """The number the head's caption gives after "kept of": every message processed since the program started."""
    found = re.search(r"kept of ([\d,]+) processed", page.locator(".a-head .a-caption").inner_text())
    return int(found.group(1).replace(",", "")) if found else 0


def second_harness(h, name, config_text, files=None, listening=True):
    """Another program on its own config folder, set up and signed in, with a harness of its own, once it listens (listening=False when no message is sent)."""
    program = Program(h.binary, h.tmp / name, h.tmp / f"{name}.log", config_text=config_text, files=files)
    try:
        program.wait_ready()
        ctx = h.browser.new_context()
        try:
            answer = ctx.request.post(program.base + "/api/setup", data={"code": program.setup_code(), "password": PASSWORD})
            if answer.status not in (200, 204):
                raise RuntimeError(f"setup of {name} answered {answer.status}")
            other = Harness(h.report, program, h.browser, h.out, h.binary, h.tmp)
            other.storage = ctx.storage_state()
        finally:
            ctx.close()
        if listening:
            wait_for_sources(other)
    except BaseException:
        program.stop()
        raise
    return other


def wait_for_messages(h, count, timeout=45, state=None):
    """Waits until the program keeps `count` messages and none is still being sent (none has the state waiting); with
    state, until one of them has that state."""
    with h.context() as (ctx, _):
        deadline = time.time() + timeout
        got = []
        while time.time() < deadline:
            _, body = h.api(ctx, "/api/messages")
            got = body["messages"]
            states = [r["outcome"]["state"] for r in got]
            if len(got) >= count and "waiting" not in states and (state is None or state in states):
                return got
            time.sleep(0.3)
        return got


MESSAGES_FIT_JS = """() => {
  const region = document.querySelector('.m-results'), panel = document.querySelector('.m-detail');
  const text = document.querySelector('.m-table tbody tr[data-id] td[data-col="text"]');
  const cut = [];
  for (const td of document.querySelectorAll('.m-table tbody tr[data-id] td')) {
    if (td.dataset.col === 'text') continue;
    const box = td.getBoundingClientRect();
    for (const el of td.querySelectorAll('*')) {
      const r = el.getBoundingClientRect();
      if (r.width && r.right > box.right + 1) cut.push(td.dataset.col + ' ' + Math.round(r.right - box.right) + 'px');
    }
  }
  return {
    textWidth: Math.round(text.getBoundingClientRect().width), cut,
    regionRight: Math.round(region.getBoundingClientRect().right), panelLeft: Math.round(panel.getBoundingClientRect().left),
    scrolls: region.scrollWidth > region.clientWidth + 1, focusable: region.tabIndex === 0 && region.getAttribute('role') === 'region' && !!region.getAttribute('aria-label'),
    pageOver: document.documentElement.scrollWidth - window.innerWidth,
  };
}"""


# True when the open row of the Messages list lies in its region's view, below the sticky header.
ROW_IN_VIEW_JS = """() => {
  const region = document.querySelector('.m-results'), row = region.querySelector('tbody tr[data-id][aria-current=true]');
  if (!row) return false;
  const r = row.getBoundingClientRect(), g = region.getBoundingClientRect(), head = region.querySelector('thead').getBoundingClientRect();
  return r.top >= head.bottom - 1 && r.bottom <= g.bottom + 1;
}"""

MESSAGES_DRAFT_MARK_JS = """() => {
  // The first Draft cell that says Would filter: its text, the boxes of the word and of "at step N", and the arrow's box against the list's region.
  const wrap = document.querySelector('.m-table td[data-col="draft"] .ui-mark-wrap');
  const range = document.createRange();
  range.selectNodeContents([...wrap.childNodes].find((n) => n.nodeType === 3));
  const at = wrap.querySelector('.ui-mark-at').getBoundingClientRect(), word = range.getBoundingClientRect();
  const chev = wrap.closest('tr').querySelector('td.ui-col-chev').getBoundingClientRect(), region = document.querySelector('.m-results').getBoundingClientRect();
  const hidden = wrap.querySelector('.visually-hidden');
  const text = (wrap.textContent.replace(hidden ? hidden.textContent : '', '')).replace(/\\s+/g, ' ').trim();
  return { text, wordLines: range.getClientRects().length, wordRight: word.right, wordBottom: word.bottom, atLeft: at.left, atTop: at.top,
           chevLeft: chev.left, chevRight: chev.right, regionLeft: region.left, regionRight: region.right };
}"""

MESSAGES_CARD_JS = """() => {
  // The card of the first message whose draft outcome is shown: whether the Running cell and the Draft cell each hold
  // what they draw, label and all (a cell that is too narrow lets its words run into the next one), and what they
  // draw against each other and against the card.
  const draft = [...document.querySelectorAll('.m-table td[data-col="draft"]')].find((td) => td.querySelector('.ui-mark-wrap') && td.getClientRects().length);
  const row = draft.closest('tr'), run = row.querySelector('td[data-col="running"]');
  const box = (el) => { const r = document.createRange(); r.selectNodeContents(el); return r.getBoundingClientRect(); };
  const a = box(run), b = box(draft), c = row.getBoundingClientRect();
  const round = (r) => [r.left, r.top, r.right, r.bottom].map(Math.round);
  return { holds: run.scrollWidth <= run.clientWidth + 1 && draft.scrollWidth <= draft.clientWidth + 1, widths: [run.scrollWidth, run.clientWidth, draft.scrollWidth, draft.clientWidth],
           overlap: a.left < b.right - 1 && b.left < a.right - 1 && a.top < b.bottom - 1 && b.top < a.bottom - 1,
           inside: [a, b].every((r) => r.width > 0 && r.left >= c.left - 1 && r.right <= c.right + 1), running: round(a), draft: round(b), card: round(c) };
}"""


def check_messages(h):
    """Every outcome the page can show, fed through a program of its own with made-up messages: sent, filtered with its
    reason, a failed send with the reply status, a failed lookup, a message with links, one from a ground station and
    the markup fixtures. Then: open one, walk its trace with the keyboard, the search, each outcome filter, in light
    and dark at 1280 and 390 px. A second program with a database, whose webhook is not there, holds a message back."""
    area = "messages"
    services = FakeServices()
    main = other = zoned = drafted = empty_h = refuser = None
    try:
        # The program of this check, and its made-up traffic. The first message meets the failing lookup.
        main = second_harness(h, "messages-a", services.config())
        send = main.program.send_udp
        send(acars_line(".N00007", "XX0007", "MADE UP FIRST MESSAGE"))
        wait_for_messages(main, 1)
        services.fail_lookup = False
        send(acars_line(".N00001", "XX0001", "MADE UP POSITION REPORT SENT"))
        send(acars_line(".N00002", "XX0002", "SHORT"))
        send(acars_line(".N00003", "XX0003", "MADE UP " + FAIL_MARKER + " REPORT"))
        send(acars_line(".N00004", "XX0004", "MADE UP UPLINK TEXT", block="A"))
        for i, text in enumerate(XSS_TEXTS):
            send(acars_line(f".N0001{i}", f"XX001{i}", text))
        records = wait_for_messages(main, 7)
        h.check(area, "the program kept the made-up messages", len(records) >= 7, str(len(records)))
        states = {r["outcome"]["state"] for r in records}
        h.check(area, "the messages cover sent, filtered and failed", {"sent", "filtered", "failed"} <= states, str(sorted(states)))
        failed_tries = [t for r in records for row in r["trace"] if row["kind"] == "send" for t in row.get("tries", []) if t.get("status") == 400]
        h.check(area, "a failed send carries the reply status", len(failed_tries) >= 1)
        h.check(area, "a failed lookup is a failed annotate row", any(row["kind"] == "annotate" and row["result"] == "failed" for r in records for row in r["trace"]))
        h.check(area, "a message has links", any(row.get("links") for r in records for row in r["trace"]))
        h.check(area, "one is from a ground station", any(r["from"] == "Ground station" for r in records))

        live = 0
        with main.visit(area, "/messages", "messages") as opened:
            for o in opened:
                o.page.locator(".m-table tbody tr").nth(6).wait_for()
                o.audit()
                text = o.page.locator(".m-results").inner_text()
                for word_ in ("Sent", "Filtered", "Failed"):
                    o.check(f"the list says {word_} in words", word_ in text, text[:200])
                o.check("markup in a message's text is shown as text", XSS_TEXTS[0] in text and XSS_TEXTS[1] in text)
                o.check("the head names the count and the host start", "processed since start" in o.page.locator(".a-head").inner_text())
                o.check("the kept line names the cap and the start", "failed or held kept, since" in o.page.locator(".m-kept").inner_text(), o.page.locator(".m-kept").inner_text())
                open_row(o, "N00003")
                panel = o.page.locator(".m-panel")
                panel.get_by_role("heading", level=2).wait_for()
                o.check("opening a message shows its head", "N00003" in panel.inner_text() and "Received" in panel.inner_text())
                steps = panel.locator(".ui-trace > li")
                o.check("its trace has one row for each module of each step", steps.count() == 4, str(steps.count()))
                o.check("the failed send shows a try with its reply status", panel.locator(".ui-tries").inner_text().count("400") >= 1, panel.locator(".ui-tries").inner_text())
                o.check("a failed send is marked in words with an icon", panel.locator('li[data-result="failed"] .mark svg').count() >= 1 and "Failed" in panel.inner_text())
                o.check("the filter's reason is a sentence with no option name", "MinTextLength" not in o.page.inner_text("body"))
                o.audit("-open")  # the open message: head, marks, tries table and links, in this theme and size
                # Keyboard: Tab goes through the links of the trace in order.
                panel.locator(".ui-trace-name").first.focus()
                seen = []
                for _ in range(4):
                    seen.append(o.page.evaluate("document.activeElement.dataset.step || document.activeElement.tagName"))
                    o.page.keyboard.press("Tab")
                o.check("Tab walks the trace's steps in order", seen[:2] == ["s1", "s2"], str(seen))
                o.check("focus is visible on a trace link", o.page.evaluate("getComputedStyle(document.activeElement).outlineStyle") != "none")
                # One step has one name: each trace row's name is the title of that step in the Pipeline list, word for word.
                named = o.page.evaluate("[...document.querySelectorAll('.m-panel .ui-trace > li')].map((li) => [li.dataset.step, li.querySelector('.ui-trace-name').textContent])")
                listing = o.page.context.new_page()
                try:
                    listing.goto(main.base + "/pipeline")
                    listing.locator(".ui-step-btn").first.wait_for()
                    titles = listing.evaluate("Object.fromEntries([...document.querySelectorAll('.ui-step-btn')].map((b) => [b.dataset.step, b.querySelector('.ui-step-title').textContent]))")
                finally:
                    listing.close()
                wrong = [f"{step}: {name_!r} is {titles.get(step)!r} in the list" for step, name_ in named if titles.get(step) != name_]
                lost = [step for step, _ in named if step not in titles]
                o.check("the Pipeline list gave the titles of the steps", bool(titles) and bool(named) and not lost, f"{len(titles)} titles, {len(named)} rows, not found: {lost[:3]}")
                o.check("a trace row names its step as the Pipeline list does", bool(named) and not wrong, "; ".join(wrong[:3]))
                if o.phone:
                    o.check("on a phone the message replaces the list", not o.page.locator(".m-list").is_visible() and o.page.get_by_role("button", name="Messages").is_visible())
                    o.page.get_by_role("button", name="Messages").click()
                    o.page.locator(".m-table").wait_for()
                    o.check("Back returns to the list", o.page.locator(".m-list").is_visible())
                # A message with links, one from a ground station, one filtered, one whose lookup failed.
                open_row(o, "N00001")
                o.check("a message with links shows them as links", o.page.locator(".m-panel .ui-trace-links a").count() >= 1)
                open_row(o, "N00004")
                o.check("a message from a ground station says so", "ground station" in o.page.locator(".m-panel .ui-facts").inner_text())
                open_row(o, "N00002")
                o.check("a filtered message gives its reason", o.page.locator('.m-panel li[data-result="filtered"] .ui-trace-detail').count() >= 1)
                # The mark in the open message names the step as the trace row does: "at step N", a dot, the title.
                said = o.page.evaluate("""() => {
                  // One trace is open here (no draft), so the mark and the row are of the same trace.
                  const heads = document.querySelectorAll('.m-panel .a-tracehead');
                  const at = document.querySelector('.m-panel .a-tracehead .ui-mark-at');
                  const row = document.querySelector('.m-panel li[data-result="filtered"] .ui-trace-name');
                  return at && row ? [at.textContent, row.textContent, heads.length] : null;
                }""")
                o.check("the open message's mark says at step N, a dot and the step's title", bool(said) and said[2] == 1 and bool(said[1]) and bool(re.fullmatch(r"at step \d+ \u00b7 " + re.escape(said[1]), said[0])), str(said))
                open_row(o, "N00007")
                o.check("a failed lookup has the same row with the word Failed and its text", o.page.locator('.m-panel li[data-step="s3"][data-result="failed"]').count() == 1 and "Failed" in o.page.locator('.m-panel li[data-step="s3"]').inner_text())
                if o.phone:
                    o.page.get_by_role("button", name="Messages").click()
                # Search.
                o.page.get_by_label("Search").fill("N00002")
                found = poll(lambda: o.page.locator(".ui-filtercount-n").inner_text().startswith("1 of "))
                o.check("search finds one message and counts it", found, o.page.locator(".ui-filtercount-n").inner_text())
                o.page.get_by_label("Search").fill("QZXQZX")
                o.page.get_by_role("heading", name="No messages match").wait_for()
                o.check("a search with no match says so and offers one action", o.page.get_by_role("button", name="Clear filter").count() == 1)
                o.page.get_by_role("button", name="Clear filter").click()
                o.page.locator(".m-table tbody tr").nth(6).wait_for()
                # Each outcome in the filter.
                options = o.page.locator("#m-out option").evaluate_all("els => els.map((e) => e.value)")
                o.check("the outcome filter lists the states the messages have", {"all", "sent", "filtered", "failed"} <= set(options), str(options))
                for value in options:
                    if value == "all":
                        continue
                    o.page.locator("#m-out").select_option(value)
                    words = o.page.evaluate("[...document.querySelectorAll('.m-table tbody tr td[data-col=running]')].map((td) => td.innerText)")
                    wanted = {"sent": "Sent", "filtered": "Filtered", "failed": "Failed", "held": "Held", "waiting": "Waiting", "finished": "Passed all steps"}[value]
                    o.check(f"filter {value}: every row says {wanted}", len(words) > 0 and all(wanted in w for w in words), str(words))
                o.page.locator("#m-out").select_option("all")
                # ?msg= opens the message, in the list.
                first = records[-1]["id"]
                o.page.goto(main.base + "/messages?msg=" + first)
                o.page.locator(".m-panel h2").wait_for()
                o.check("?msg= opens that message", "N00007" in o.page.locator(".m-panel").inner_text())
                o.page.goto(main.base + "/messages?msg=m999999")
                o.page.get_by_text("no longer kept").wait_for()
                o.check("a message that is not kept is said so", o.page.get_by_text("no longer kept").is_visible())
                # A message that arrives while the page is open joins the list without a reload.
                # The caption's total counts every message the program has processed, so it holds however many are kept
                # and however many the page shows at once.
                o.page.locator(".m-table tbody tr").nth(0).wait_for()
                total_before = processed_total(o.page)
                send(acars_line(f".N0004{live}", f"XX004{live}", "MADE UP LIVE MESSAGE"))
                live += 1
                tail = f"N0004{live - 1}"
                counted = poll(lambda: processed_total(o.page) > total_before, 20)

                def first_row():
                    # Read through evaluate so a list that is empty for a moment gives "" at once and not a wait
                    # that ends in an exception.
                    return o.page.evaluate("() => document.querySelector('.m-table tbody tr')?.innerText ?? ''")

                in_list = poll(lambda: tail in first_row(), 20)
                o.check("a message sent while the page is open appears without a reload", counted and in_list, f"total {total_before}, counted {counted}, first row {first_row()[:80]!r}")
                o.check("Ground station is never worded Tower on this page", "Tower" not in o.page.inner_text("body"))
        # A message nothing has kept yet, and no message at all, are states of their own.
        with main.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(main.base + "/messages?msg=not-an-id")
            page.locator(".m-table").wait_for()
            h.check(area, "an id that is not an id is refused in words", page.get_by_text("not a message id").count() == 1)

        # The second program has a database, so a message that cannot be sent is held for the next start.
        # A port that is taken but not listening refuses every connection, and no other program can be given it meanwhile.
        refuser = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        refuser.bind(("127.0.0.1", 0))
        other = second_harness(h, "messages-b", services.config(database=str(h.tmp / "messages-b" / "messages.db").replace("\\", "/"), hook=refuser.getsockname()[1]))
        other.program.send_udp(acars_line(".N00021", "XX0021", "MADE UP HELD REPORT"))
        records = wait_for_messages(other, 1, timeout=90, state="held")
        h.check(area, "with a database a refused send is held", bool(records) and records[0]["outcome"]["state"] == "held", f"{len(records)} kept: {[r['outcome'] for r in records]}")
        with other.visit(area, "/messages", "messages-held") as opened:
            for o in opened:
                o.page.locator(".m-table tbody tr").first.wait_for()
                o.audit()
                o.check("the list says Held in words", "Held" in o.page.locator(".m-results").inner_text())
                open_row(o, "N00021")
                o.audit("-open")
                o.check("its trace shows the send row as held with its try", o.page.locator('.m-panel li[data-result="held"]').count() == 1 and o.page.locator(".m-panel .ui-tries tbody tr").count() >= 1 and o.page.locator(".m-panel .ui-tries .ui-fail").count() >= 1)
                # The webhook's port refuses the connection: the Reply cell says so in a sentence, the program's line is muted under it.
                fail = o.page.locator(".m-panel .ui-tries .ui-fail").first
                o.check("a try that could not connect says so in a sentence, with the program's line under it in muted text",
                        "The program cannot reach the address. Check the address, and that the service is running." in fail.inner_text()
                        and fail.locator(".ui-try-line").count() == 1 and "Post" in fail.locator(".ui-try-line").inner_text(), fail.inner_text())
        # A program with a time zone set: a time is in that zone with UTC in brackets, and one from an earlier day has its date.
        zoned = second_harness(h, "messages-z", services.config(timezone="America/New_York"))
        zoned.program.send_udp(acars_line(".N00031", "XX0031", "MADE UP ZONE REPORT"))
        zoned.program.send_udp(acars_line(".N00032", "XX0032", "MADE UP OLDER REPORT", ago=30 * 3600))
        zoned.program.send_udp(acars_line(".N00033", "XX0033", "MADE UP LONG REPORT " + "WORD " * 40 + "LONGTOKEN" * 12))
        wait_for_messages(zoned, 3)
        with zoned.visit(area, "/messages", "messages-zone", themes=["light"], sizes=("desktop",)) as opened:
            for o in opened:
                o.page.locator(".m-table tbody tr").nth(1).wait_for()
                in_zone = r"\d\d:\d\d:\d\d E[SD]T\s+\((\d{1,2} [A-Za-z]{3}, )?\d\d:\d\d:\d\d UTC\)"
                open_row(o, "N00031")
                head = o.page.locator(".m-panel .ui-facts-time time").inner_text()
                o.check("the head shows the time in the set zone with UTC in brackets", re.search(in_zone, head) is not None and "UTC" in head, head)
                o.check("a message from today has no date", re.match(r"\d\d:", head) is not None, head)
                cell = o.page.locator(".m-table tbody tr", has_text="N00031").locator("time").first.inner_text()
                o.check("the list shows the time in the set zone with UTC in brackets", re.search(r"^\d\d:\d\d:\d\d\s+\((\d{1,2} [A-Za-z]{3}, )?\d\d:\d\d:\d\d", cell) is not None, cell)
                open_row(o, "N00032")
                old = o.page.locator(".m-panel .ui-facts-time time").inner_text()
                o.check("a message from an earlier day has its date in the head", re.match(r"\d{1,2} [A-Za-z]{3} (\d{4} )?\d\d:", old) is not None and re.search(in_zone, old) is not None, old)
        # The table beside the open message at tablet widths: its columns follow the room the table's region has, and nothing
        # runs out of its cell (the Replay rows were cut the same way). A long text and a time in a set zone, the widest cell.
        for width in (1024, 768):
            with zoned.context(size=(width, 800)) as (ctx, _):
                page = ctx.new_page()
                page.goto(zoned.base + "/messages")
                page.locator(".m-table tbody tr").nth(2).wait_for()
                at_rest(page)
                fit = page.evaluate(MESSAGES_FIT_JS)
                h.check(area, f"at {width} px the text column keeps room to read", fit["textWidth"] >= 100, f"{fit['textWidth']}px")
                h.check(area, f"at {width} px nothing runs out of its cell", not fit["cut"], "; ".join(fit["cut"]))
                h.check(area, f"at {width} px the list does not run under the open message", fit["regionRight"] <= fit["panelLeft"] + 1, f"list ends at {fit['regionRight']}, the message starts at {fit['panelLeft']}")
                h.check(area, f"at {width} px a list wider than its room scrolls in a region the keyboard reaches", not fit["scrolls"] or fit["focusable"], str(fit))
                h.check(area, f"at {width} px there is no sideways scrolling of the page", fit["pageOver"] <= 1, f"{fit['pageOver']}px")
                page.close()
        # A row past the first screen of the table's own scrolling region, opened with the keyboard: it is brought into the
        # region's view, below the sticky header, not left under it or out of sight.
        for i in range(12):
            zoned.program.send_udp(acars_line(f".N0004{i:x}", f"XX004{i:x}", "MADE UP FILLER REPORT " + "WORD " * 6, ago=60 + i))
        wait_for_messages(zoned, 15)
        with zoned.context(size=(1024, 600)) as (ctx, _):
            page = ctx.new_page()
            page.goto(zoned.base + "/messages")
            page.locator(".m-table tbody tr").nth(14).wait_for()
            last = page.locator(".m-table tbody tr[data-id]").last
            last.locator(".ui-rowbtn").focus()
            page.keyboard.press("Enter")
            # The row is open once it is the current one and the region has brought it under the header (it stops moving).
            until(page, "document.querySelector('.m-results tbody tr[data-id][aria-current=true]') !== null")
            until(page, ROW_IN_VIEW_JS)
            box = page.evaluate("""() => {
              const region = document.querySelector('.m-results'), head = region.querySelector('thead').getBoundingClientRect();
              const row = region.querySelector('tbody tr[data-id][aria-current=true]');
              const r = row.getBoundingClientRect(), g = region.getBoundingClientRect();
              return { scrolls: region.scrollHeight > region.clientHeight + 1, top: r.top, bottom: r.bottom, head: head.bottom, regionBottom: g.bottom };
            }""")
            h.check(area, "at 1024 px the region scrolls when there are more rows than fit", box["scrolls"], str(box))
            h.check(area, "a row opened by keyboard past the first screen lies in the region's view, below the sticky header",
                    box["top"] >= box["head"] - 1 and box["bottom"] <= box["regionBottom"] + 1, str(box))
            page.close()
        # A draft that filters one message: the Draft cell reads "Would filter at step N" in that order, on screen as in the
        # page's text, and the row's arrow lies inside the list's region at every width (the columns scroll beside it).
        drafted = second_harness(h, "messages-d", services.config())
        for tail, flight, text in ((".N00061", "XX0061", "MADE UP POSITION REPORT SENT"), (".N00062", "XX0062", "MADE UP UPLINK TEXT LONGER"),
                                   (".N00063", "XX0063", "MADE UP A MUCH LONGER REPORT TEXT THAT RUNS ON FOR A GOOD WHILE")):
            drafted.program.send_udp(acars_line(tail, flight, text))
        wait_for_messages(drafted, 3)
        with drafted.context() as (ctx, _):
            h.check(area, "a draft that filters one message is accepted",
                    draft_ops(drafted, ctx, [{"op": "set", "path": ["Steps", 0, "Filter", "Builtin", "MinTextLength"], "value": 27}]) == 200)
            # The draft's preview of the kept messages is made a moment after the draft: the page is opened once it is there.
            h.check(area, "the draft's preview covers the kept messages",
                    poll(lambda: any(m.get("draft") for m in drafted.api(ctx, "/api/messages")[1]["messages"]), 30))
        for width, height in ((1280, 800), (1024, 600)):
            with drafted.context(size=(width, height)) as (ctx, _):
                page = ctx.new_page()
                page.goto(drafted.base + "/messages")
                page.locator('.m-table td[data-col="draft"] .ui-mark-wrap').first.wait_for(timeout=20000)
                # The table has settled once the boxes read are the same three times running (the columns size themselves as it fills).
                mark, same = page.evaluate(MESSAGES_DRAFT_MARK_JS), 0
                for _ in range(50):
                    page.wait_for_timeout(100)
                    again = page.evaluate(MESSAGES_DRAFT_MARK_JS)
                    same = same + 1 if again == mark else 0
                    mark = again
                    if same >= 2:
                        break
                h.check(area, f"at {width} px the Draft cell reads Would filter, then at step N, in the page's text", mark["text"] == "Would filter at step 1", mark["text"])
                h.check(area, f"at {width} px the word Would filter stays on one line", mark["wordLines"] == 1, str(mark))
                h.check(area, f"at {width} px at step N is not beside the end of Would filter on the same line", mark["atTop"] >= mark["wordBottom"] - 1 or mark["atLeft"] >= mark["wordRight"] - 1, str(mark))
                h.check(area, f"at {width} px the row's arrow lies inside the list's region", mark["chevLeft"] >= mark["regionLeft"] - 1 and mark["chevRight"] <= mark["regionRight"] + 1, str(mark))
                page.close()
        # On a phone the list is cards. The draft outcome, with its step and its change, lies under the running one:
        # neither covers the other, and both stay inside the card.
        with drafted.context(size="phone") as (ctx, _):
            page = ctx.new_page()
            page.goto(drafted.base + "/messages")
            if need(h, area, "on a phone the card of a message the draft would filter shows its draft outcome", page.locator('.m-table td[data-col="draft"] .ui-mark-wrap').first, 20000):
                at_rest(page)
                card = page.evaluate(MESSAGES_CARD_JS)
                h.check(area, "on a phone the Running and the Draft cell each hold what they draw", card["holds"], str(card))
                h.check(area, "on a phone the draft outcome does not cover the running one", not card["overlap"], str(card))
                h.check(area, "on a phone both outcomes lie inside the card", card["inside"], str(card))
            page.close()
        # A long step title in the open message, at 320 px (the narrowest screen the pages are made for, where this title
        # has no room on one line): "at step N" stays whole, the title wraps, nothing runs past the screen.
        with drafted.context(size=(320, 700)) as (ctx, _):
            h.check(area, "a draft whose step has a longer title is accepted",
                    draft_ops(drafted, ctx, [{"op": "set", "path": ["Steps", 0, "Filter", "Builtin", "HasText"], "value": True},
                                             {"op": "set", "path": ["Steps", 0, "Filter", "Builtin", "Invert"], "value": True}]) == 200)

            # The preview of this draft, not of the one before it: the row and the title in the panel are then this draft's.
            def previewed():
                _, cfg_now = drafted.api(ctx, "/api/config")
                _, status_now = drafted.api(ctx, "/api/status")
                made = status_now.get("preview") or {}
                return bool(cfg_now.get("draft")) and made.get("state") == "done" and made.get("draftRev") == cfg_now["draft"]["rev"]

            h.check(area, "the preview of the draft with the longer title is made", poll(previewed, 30))
            page = ctx.new_page()
            page.goto(drafted.base + "/messages")
            drafted_row = page.locator(".m-table tbody tr", has=page.locator('td[data-col="draft"] .ui-mark-wrap')).first
            if need(h, area, "a row the draft would filter is listed at 320 px", drafted_row, 30000):
                drafted_row.locator(".ui-rowbtn").click()
                # The panel holds the traces twice, laid out for a wide and for a narrow screen: the one that shows is meant.
                if need(h, area, "the open message names the step of the draft outcome with its title", page.locator(".m-panel .ui-mark-titled").locator("visible=true").first, 20000):
                    fits = page.evaluate("""() => {
                      const marks = [...document.querySelectorAll('.m-panel .ui-mark-titled')].filter((m) => m.offsetParent !== null);
                      const at = marks.map((m) => m.querySelector('.ui-mark-at'));
                      // The lines its words take: the height of what it draws against the height of one piece of it.
                      const linesOf = (el) => { const r = document.createRange(); r.selectNodeContents(el); const b = [...r.getClientRects()]; return Math.round((Math.max(...b.map((x) => x.bottom)) - Math.min(...b.map((x) => x.top))) / b[0].height); };
                      return { n: marks.length, right: Math.max(...marks.map((m) => m.getBoundingClientRect().right)), width: document.documentElement.clientWidth,
                               page: document.documentElement.scrollWidth, text: at.map((a) => a.textContent), lines: Math.max(...at.map(linesOf)),
                               stepWhole: at.every((a) => a.querySelector('.ui-mark-step').getClientRects().length === 1) };
                    }""")
                    h.check(area, "at 320 px a long step title in the open message wraps inside the screen and 'at step N' stays whole",
                            fits["n"] > 0 and fits["right"] <= fits["width"] + 1 and fits["page"] <= fits["width"] + 1 and fits["stepWhole"], str(fits))
                    # A title that fits on one line would pass with or without the rule that lets it wrap.
                    h.check(area, "at 320 px the title in the open message is long enough to take more than one line", fits["lines"] > 1, str(fits))
            page.close()
        # The draft's preview is made a moment after the draft, and a page may be open by then (another tab made the
        # draft, or this page was opened in between): the Draft column comes by itself, and goes with the draft.
        with drafted.context() as (ctx, _):
            draft_cells = '.m-table td[data-col="draft"]'

            def discard():
                _, cfg_now = drafted.api(ctx, "/api/config")
                return ctx.request.delete(drafted.base + "/api/draft", headers={"If-Match": cfg_now["draft"]["rev"]}, data={}).status

            h.check(area, "the draft is discarded", discard() in (200, 204))
            page = ctx.new_page()
            page.goto(drafted.base + "/messages")
            if need(h, area, "the list is drawn with no draft", page.locator(".m-table tbody tr").first, 20000):
                h.check(area, "with no draft the list has no Draft column", page.locator(draft_cells).count() == 0)
                h.check(area, "a draft made while the page is open is accepted",
                        draft_ops(drafted, ctx, [{"op": "set", "path": ["Steps", 0, "Filter", "Builtin", "MinTextLength"], "value": 27}]) == 200)
                h.check(area, "the Draft column comes by itself when the draft's preview is made",
                        appears(page.locator(draft_cells + " .ui-mark-wrap").first, 30000))
                h.check(area, "the draft is discarded while the page is open", discard() in (200, 204))
                h.check(area, "the Draft column goes by itself when the draft is discarded", poll(lambda: page.locator(draft_cells).count() == 0, 15))
            page.close()
        drafted.program.stop()
        # No message at all: the empty state, with its cause and one action.
        empty_h = second_harness(h, "messages-c", services.config())
        with empty_h.visit(area, "/messages", "messages-empty", themes=["light"], sizes=("desktop",)) as opened:
            for o in opened:
                o.page.get_by_role("heading", name="No messages yet").wait_for()
                o.audit()
                o.check("no messages: the cause and one action", "Nothing has reached step 1" in o.page.locator(".empty").inner_text() and o.page.locator(".empty button").count() == 1)
        empty_h.program.stop()
    finally:
        for hh in (main, other, zoned, drafted, empty_h):
            if hh:
                hh.program.stop()
        if refuser:
            refuser.close()
        services.stop()


LLM_CONFIG = ROOT / "testdata" / "gui" / "llm.yaml"
PASTED = "PASTED-MADE-UP-9F3A"  # what the check pastes into the sign-in box: it must be found nowhere on the page


class FakeModel:
    """A small web server that answers a chat request as a model would, after a short delay so that the busy button can be
    seen. Test connection makes a real round trip to it. stop() makes the next test fail the way a dead service does."""

    def __init__(self, delay=2.5):
        import threading
        from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

        reply = json.dumps({"choices": [{"finish_reason": "stop", "message": {"role": "assistant", "content": '{"ok": true}'}}], "usage": {"total_tokens": 10}}).encode()

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                self.rfile.read(int(self.headers.get("Content-Length") or 0))
                time.sleep(delay)
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(reply)))
                self.end_headers()
                self.wfile.write(reply)

            def log_message(self, *args):
                pass

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.running = True

    def stop(self):
        if self.running:
            self.server.shutdown()
            self.server.server_close()
            self.running = False

    def config(self):
        text = LLM_CONFIG.read_text(encoding="utf-8").replace("__MODEL__", str(self.port))
        return "\n".join(line for line in text.split("\n") if line != "") + "\n"


class FakeSignIn:
    """The provider side of a sign-in, which a check cannot reach. GET /api/llm/signin is the program's real answer (its
    signedIn and pending are replaced by what this object holds); start, finish, signout and models are answered here, in the
    form internal/app/llm_api_test.go shows. Every body the page sent is kept in sent."""

    # The program's own notice ends with the name of a config option. The page must not show it (see the dialog check).
    NOTICE = "This lets the program use your made-up plan. It is for a program you run yourself. To use it, the config also needs SignIn: {BackgroundUse: true}."

    def __init__(self):
        self.signed = {}
        self.pending = {}
        self.finish = []  # (status, body) answers, taken in order
        self.sent = []
        self.models = [{"slug": "made-up-large", "name": "Made Up Large"}, {"slug": "made-up-small", "name": "Made Up Small"}]
        self.model_calls = 0
        self.lifetime = 15 * 60  # seconds a started sign-in lasts
        self.signout_message = "Signed out."
        self.unexpected = 0  # finish requests that no answer was prepared for
        self.clients = {}  # provider -> clientConfigured, to say what the program does not say for the made-up config

    def install(self, page):
        def expires():
            import datetime

            return (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=self.lifetime)).strftime("%Y-%m-%dT%H:%M:%SZ")

        def reply(route, status, body):
            route.fulfill(status=status, content_type="application/json", body=json.dumps(body))

        def status(route):
            real = route.fetch().json()
            for entry in real["providers"]:
                entry["signedIn"] = self.signed.get(entry["provider"], entry["signedIn"])
                if entry["provider"] in self.clients:
                    entry["clientConfigured"] = self.clients[entry["provider"]]
                if entry["provider"] in self.pending:
                    entry["pending"] = self.pending[entry["provider"]]
            reply(route, 200, real)

        def start(route):
            body = json.loads(route.request.post_data)
            self.sent.append(("start", body))
            provider = body["provider"]
            pending = {"id": "made-up-id", "provider": provider, "url": "https://signin.example.test/authorize?client=made-up", "expiresAt": expires()}
            if provider == "chatgpt":
                pending["notice"] = self.NOTICE
            self.pending[provider] = pending
            reply(route, 200, pending)

        def finish(route):
            self.sent.append(("finish", json.loads(route.request.post_data)))
            if not self.finish:
                self.unexpected += 1
                reply(route, 500, {"error": "unexpected", "message": "no answer was prepared for this finish request"})
                return
            code, body = self.finish.pop(0)
            if code == 200:
                self.signed[body["provider"]] = True
                self.pending.pop(body["provider"], None)
            reply(route, code, body)

        def signout(route):
            body = json.loads(route.request.post_data)
            self.sent.append(("signout", body))
            self.signed[body["provider"]] = False
            reply(route, 200, {"message": self.signout_message})

        def models(route):
            self.model_calls += 1
            reply(route, 200, {"models": self.models})

        page.route("**/api/llm/signin", status)
        page.route("**/api/llm/signin/start", start)
        page.route("**/api/llm/signin/finish", finish)
        page.route("**/api/llm/signout", signout)
        page.route("**/api/llm/signin/models*", models)


# The answers of 400 and over that this check makes on purpose, by route: the browser logs each as a console error, and only these
# are left out. Any other refusal, and any 404 under /assets, is an error of the page.
PROVOKED = {"/api/llm/test": {409, 422, 429, 500}, "/api/llm/signin/finish": {404, 422}}


def own_errors(console, also=None):
    """The console lines that are errors of the page: every error but a refusal the check provoked on purpose, which is told
    by its status and the address that was asked (also adds routes for one case)."""
    provoked = {path: set(codes) for path, codes in PROVOKED.items()}
    for path, codes in (also or {}).items():
        provoked.setdefault(path, set()).update(codes)
    found = []
    for line in console:
        if not line.startswith(("error", "pageerror")):
            continue
        refused = re.search(r"Failed to load resource: the server responded with a status of (\d+).*\[(\S*)\]$", line)
        if refused and int(refused.group(1)) in provoked.get(urlparse(refused.group(2)).path, ()):
            continue
        found.append(line)
    return found


def open_llm_step(page, phone, position):
    """Chooses the step at this place in the list (from 1); on a phone the editor then takes the screen."""
    page.locator(".ui-step-btn").nth(position - 1).click()
    page.locator(".ui-editor").wait_for()


def refuse_test(status, code):
    """A route handler that answers with this refusal, whose message is a line the page must not show."""
    return lambda route: route.fulfill(status=status, json={"error": code, "message": "a made-up line that names a path"})


def check_llm(h):
    """The language model controls of the step form. A program of its own has one filter step that points at a small web
    server of this check (so Test connection makes a real round trip), and two steps that sign in through a browser, which
    nothing here can reach: GET /api/llm/signin is the program's own answer, and start, finish, signout and models are
    answered through Playwright routes. See the README for which part is which."""
    area = "llm"
    # What counts as an error of the page: a refusal this check provokes passes, and every other one fails, a missing file first.
    def refused(status, path):
        return f"error: Failed to load resource: the server responded with a status of {status} () [http://127.0.0.1:1{path}]"

    h.check(area, "a refusal the check provokes is left out of the console errors", not own_errors([refused(429, "/api/llm/test"), refused(422, "/api/llm/signin/finish")]))
    h.check(area, "any other refusal is an error, a missing file under /assets included", all(own_errors([refused(status, path)]) for status, path in [(404, "/assets/css/llm.css"), (404, "/assets/js/ui/llm.js"), (500, "/api/llm/signin"), (404, "/api/llm/test"), (401, "/api/status")]))
    model = FakeModel()
    other = None
    try:
        other = second_harness(h, "llm", model.config(), listening=False)  # no message is sent here, so it does not wait for the sources
        fake = FakeSignIn()
        # 1. The form and the dialog in every theme and size (no test is run here: one a session every 10 seconds).
        with other.visit(area, "/pipeline", "llm") as opened:
            for o in opened:
                fake.signed.clear()
                fake.pending.clear()
                fake.install(o.page)
                o.page.locator(".ui-steps .ui-step").first.wait_for()
                open_llm_step(o.page, o.phone, 1)
                button = o.page.get_by_role("button", name="Test connection")
                button.wait_for()
                o.check("Test connection is under the connection fields of the filter step, ready to use", button.is_enabled() and o.page.locator(".ui-llm-testbox .hint").is_hidden())
                o.check("a step that signs in with an API key has no sign-in row", o.page.locator(".ui-llm-row:visible").count() == 0)
                o.audit(" form")
                if o.phone:
                    o.page.locator(".a-back").click()
                open_llm_step(o.page, o.phone, 2)
                row = o.page.locator(".ui-llm-row:visible")
                row.wait_for()
                o.check("the sign-in row says Not signed in, with an icon and a button", row.inner_text().startswith("Not signed in") and row.locator(".ui-llm-state svg").count() == 1 and row.get_by_role("button", name="Sign in").count() == 1, row.inner_text())
                o.check("with no hint to give, the button is described by the state line alone, and the hint is hidden", len((row.get_by_role("button", name="Sign in").get_attribute("aria-describedby") or "").split()) == 1 and row.locator(".hint").is_hidden())
                row.get_by_role("button", name="Sign in").click()
                dialog = o.page.locator("dialog.ui-llm-dialog")
                dialog.wait_for()
                link = dialog.get_by_role("link", name="Open the sign-in page")
                o.check("the dialog is a modal native dialog with the provider named", o.page.evaluate("document.querySelector('dialog.ui-llm-dialog').matches(':modal')") and dialog.get_by_role("heading", name="Sign in to OpenRouter").count() == 1)
                o.check("step 1 is a link to the sign-in page that opens a new tab, safely, and shows the host in words", link.get_attribute("href").startswith("https://signin.example.test/") and link.get_attribute("target") == "_blank" and "noopener" in link.get_attribute("rel") and "noreferrer" in link.get_attribute("rel") and "signin.example.test" in dialog.inner_text())
                o.check("focus moved into the dialog", o.page.evaluate("document.querySelector('dialog.ui-llm-dialog').contains(document.activeElement)"))
                o.check("step 2 says a code is shown, and step 3 has a labelled box and the primary Finish", "shows a code" in dialog.inner_text() and dialog.get_by_label("Code from the page").count() == 1 and dialog.get_by_role("button", name="Finish").count() == 1 and "btn-primary" in dialog.get_by_role("button", name="Finish").get_attribute("class"))
                o.check("the expiry is a time in the set zone with UTC", dialog.locator(".ui-llm-expires time").count() == 1 and "UTC" in dialog.locator(".ui-llm-expires").inner_text(), dialog.locator(".ui-llm-expires").inner_text())
                o.audit(" dialog")
                o.page.keyboard.press("Escape")
                dialog.wait_for(state="detached")
                o.check("Escape closes the dialog and focus returns to Sign in", o.page.evaluate("document.activeElement.textContent.trim()") == "Sign in")
                o.check("no console error", not own_errors(o.watch.console[o.before:]), "; ".join(own_errors(o.watch.console[o.before:])[:3]))
        # 2. Test connection, step by step, in one browser (a test is allowed once every 10 seconds for a web session).
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(other.base + "/pipeline")
            page.locator(".ui-steps .ui-step").first.wait_for()
            button = page.locator(".ui-llm-test")  # by class: while it runs its name is Testing
            result = page.locator(".ui-llm-result")
            button.wait_for()
            h.check(area, "the result line is a polite live region", result.get_attribute("aria-live") == "polite")
            button.click()
            h.check(area, "the button turns busy as soon as the test starts", poll(lambda: button.get_attribute("aria-busy") == "true", 5))
            h.check(area, "while the test runs the button says Testing and is busy", "Testing" in button.inner_text() and button.get_attribute("aria-busy") == "true", button.inner_text())
            page.locator(".ui-llm-result", has_text="Connected.").wait_for(timeout=15000)
            h.check(area, "a model that answers shows Connected. with an icon", result.locator("svg").count() == 1 and result.get_attribute("data-state") == "ok")
            h.check(area, "the button is itself again after the test", button.get_attribute("aria-busy") is None and "Test connection" in button.inner_text())
            # The program lets one test through every 10 seconds: the button says so at once, without a refusal first.
            hint = page.locator(".ui-llm-testbox .hint")
            first = hint.inner_text()
            h.check(area, "after a finished test the wait is said at once and the button is off", re.fullmatch(r"Wait \d+ seconds? before testing again\.", first) is not None and button.is_disabled() and "Connected." in result.inner_text(), first)
            # The result line is a live region: it is not drawn again on each tick of the wait.
            page.evaluate("window.__mutations = 0; new MutationObserver((r) => { window.__mutations += r.length; }).observe(document.querySelector('.ui-llm-result'), { childList: true, subtree: true, characterData: true });")
            h.check(area, "the wait is counted down on screen", poll(lambda: hint.inner_text() != first, 4))
            h.check(area, "the live result line is not touched while the wait counts down", page.evaluate("window.__mutations") == 0, str(page.evaluate("window.__mutations")))
            # A real refusal: a new page has no wait of its own, and the program is still inside its 10 seconds.
            page.reload()
            page.locator(".ui-steps .ui-step").first.wait_for()
            button = page.locator(".ui-llm-test")
            result = page.locator(".ui-llm-result")
            hint = page.locator(".ui-llm-testbox .hint")
            button.wait_for()
            if need(h, area, "after a reload the button is on, whatever the program still counts", button, 10000) and poll(lambda: not button.is_disabled(), 5):
                button.click()
                hint.wait_for(state="visible")
                first = hint.inner_text()
                h.check(area, "a test inside the 10 seconds is refused by the program and the wait is said in words", re.fullmatch(r"Wait \d+ seconds? before testing again\.", first) is not None and button.is_disabled(), first)
                h.check(area, "a refusal is not a result: no line is drawn for it", result.inner_text().strip() == "")
                h.check(area, "the wait is over in time and the button works again", poll(lambda: not button.is_disabled(), 15) and hint.is_hidden())
            model.stop()
            if need(h, area, "the button is on to test the stopped service", button, 5000) and poll(lambda: not button.is_disabled(), 15):
                button.click()
                page.locator(".ui-llm-result[data-state='failed']").wait_for(timeout=20000)
                said = result.locator(".ui-llm-said > span").inner_text().strip()
                detail = result.locator(".ui-llm-detail")
                h.check(area, "with the service gone the main line is plain words, with an icon", said == "The program cannot reach the address. Check the address, and that the service is running." and result.locator("svg").count() == 1, said)
                h.check(area, "and the program's own line is the muted detail under it", detail.count() == 1 and "muted" in detail.get_attribute("class") and detail.inner_text().strip() != "" and detail.inner_text().strip() not in said, detail.inner_text() if detail.count() else "")
                h.shot(page, "llm-test-failed")
            # The step changes: the line goes. Then a change that is not applied turns the button off, with the reason.
            open_llm_step(page, False, 2)
            open_llm_step(page, False, 1)
            h.check(area, "the result is cleared when the step changes", result.inner_text().strip() == "")
            page.get_by_label("Model", exact=True).fill("another-made-up-model")
            poll(lambda: button.is_disabled(), 6)
            page.get_by_label("Model", exact=True).blur()
            poll(lambda: "Apply first: the test uses the saved config." in page.locator(".ui-llm-testbox .hint").inner_text())
            h.check(area, "a change that is not applied turns the button off with the reason beside it", button.is_disabled() and "Apply first: the test uses the saved config." in page.locator(".ui-llm-testbox .hint").inner_text(), page.locator(".ui-llm-testbox .hint").inner_text())
            h.shot(page, "llm-apply-first")
            h.check(area, "no console error while testing", not own_errors(watch.console), "; ".join(own_errors(watch.console)[:3]))
        # 3. The sign-in dialog with the keyboard, and each answer of the routes.
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            fake.signed.clear()
            fake.pending.clear()
            fake.sent.clear()
            fake.install(page)
            requests = []  # (url, body) of every request the page makes
            page.on("request", lambda r: requests.append((r.url, r.post_data or "")))
            page.goto(other.base + "/pipeline")
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 3)
            row = page.locator(".ui-llm-row:visible")
            row.wait_for()
            sign = row.get_by_role("button", name="Sign in")
            h.check(area, "a step whose provider is ChatGPT also gets a row, found from the program's answer", row.inner_text().startswith("Not signed in"), row.inner_text())
            sign.focus()
            page.keyboard.press("Enter")
            dialog = page.locator("dialog.ui-llm-dialog")
            dialog.wait_for()
            text = dialog.inner_text()
            h.check(area, "the notice is a fixed sentence that names the setting by its label", "Allow use in the background" in text and "Sign-in made beforehand" in text, text)
            h.check(area, "the program's own notice, which names the option, is not shown", "BackgroundUse" not in text and "SignIn" not in text and "{" not in text and "made-up plan" not in text, text)
            h.check(area, "step 2 says to copy the address from the address bar", "address bar" in dialog.inner_text() and dialog.get_by_label("Address from the address bar").count() == 1)
            h.audit(area, page, watch, "the ChatGPT dialog", False, errors_before=len(watch.console))
            visited = set()
            trail = []
            inside = True
            for key, count in (("Tab", 8), ("Shift+Tab", 3)):
                for _ in range(count):
                    page.keyboard.press(key)
                    where = page.evaluate("(() => { const a = document.activeElement; const d = document.querySelector('dialog.ui-llm-dialog'); return a === document.body ? 'body' : d.contains(a) ? a.tagName + ':' + (a.textContent || '').trim().slice(0, 12) : 'page'; })()")
                    visited.add(where)
                    trail.append(where)
                    inside = inside and where != "page"
            # The browser's own chrome is one stop of a Tab round in a modal dialog, and then document.activeElement is the body. It is
            # never the stop of two presses in a row (focus lost), and the next press goes back to a control of the dialog.
            lost = any(a == "body" and b == "body" for a, b in zip(trail, trail[1:]))
            h.check(area, "Tab and Shift+Tab never reach the page behind the open dialog, and focus on the body is never kept", inside and not lost, str(trail))
            h.check(area, "Tab goes round the link, the box, Finish and Close", {"A:Open the sig"} <= visited and any(v.startswith("INPUT") for v in visited) and "BUTTON:Finish" in visited and any(v.startswith("BUTTON:Close") for v in visited), str(sorted(visited)))
            box = dialog.get_by_label("Address from the address bar")
            # A paste that does not work: words beside the box, the way out, nothing echoed.
            fake.finish[:] = [(422, {"error": "bad_input", "message": "that is not an address. Paste it again."})]
            box.fill(PASTED)
            page.keyboard.press("Enter")
            err = dialog.locator(".ui-llm-err")
            err.get_by_text("That did not work. Paste it again.").wait_for()
            h.check(area, "a paste that cannot be read says so beside the box and keeps the box to edit", box.get_attribute("aria-invalid") == "true" and box.input_value() == PASTED)
            h.check(area, "what was pasted is sent in the body of the finish request only", [b for k, b in fake.sent if k == "finish"] == [{"id": "made-up-id", "input": PASTED}] and PASTED not in dialog.inner_text() and PASTED not in page.url)
            # A sign-in that did not go through: Start again.
            fake.finish[:] = [(422, {"error": "signin_failed", "message": "invalid_grant"})]
            page.keyboard.press("Enter")
            err.get_by_text("The sign-in did not go through.").wait_for()
            again = err.get_by_role("button", name="Start again")
            h.check(area, "a sign-in that did not go through offers Start again, and the box is emptied", again.count() == 1 and box.input_value() == "" and "invalid_grant" not in dialog.inner_text())
            again.click()
            h.check(area, "Start again asks the program for a new sign-in", poll(lambda: [k for k, _ in fake.sent].count("start") == 2, 5), str([k for k, _ in fake.sent]))
            h.check(area, "and the box is there to paste into again", dialog.get_by_label("Address from the address bar").input_value() == "")
            h.check(area, "focus is put on the link to the sign-in page, in the new body", poll(lambda: page.evaluate("document.activeElement.classList.contains('ui-llm-link')"), 3), page.evaluate("document.activeElement.outerHTML.slice(0, 80)"))
            # A sign-in that has ended.
            fake.finish[:] = [(404, {"error": "no_signin", "message": "that sign-in has ended: start again"})]
            dialog.get_by_label("Address from the address bar").fill(PASTED)
            page.keyboard.press("Enter")
            dialog.locator(".ui-llm-err").get_by_text("That sign-in has ended.").wait_for()
            # Success: the models come back with it. Meanwhile another tab writes the draft, which draws the editor again behind
            # the dialog: the button that opened it is gone, and the answer still has to be seen and focus has to land.
            fake.finish[:] = [(200, {"provider": "chatgpt", "signedIn": True, "models": fake.models})]
            dialog.get_by_role("button", name="Start again").click()
            box = dialog.get_by_label("Address from the address bar")
            page.evaluate("window.__opener = document.querySelector('.ui-llm-row:not([hidden]) .ui-llm-signin')")
            other_tab = ctx.new_page()
            other_tab.goto(other.base + "/pipeline")
            other_tab.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(other_tab, False, 3)
            other_tab.get_by_label("Model", exact=True).fill("made-up-chat-2")
            other_tab.get_by_label("Model", exact=True).blur()
            drawn_again = poll(lambda: page.evaluate("!window.__opener.isConnected"), 10)
            other_tab.close()
            h.check(area, "a draft written elsewhere draws the editor again behind the open dialog", drawn_again)
            box.fill(PASTED)
            dialog.get_by_role("button", name="Finish").click()
            dialog.wait_for(state="detached")
            row.get_by_text("Signed in", exact=True).wait_for()
            h.check(area, "after Finish the dialog closes, focus is on the row's Sign out, and it says Signed in with Sign out", poll(lambda: page.evaluate("document.activeElement.textContent.trim()") == "Sign out", 3) and row.get_by_role("button", name="Sign out").count() == 1, row.inner_text())
            h.check(area, "the answer is seen in the row that was drawn again", "Signed in to ChatGPT." in row.inner_text(), row.inner_text())
            model_box = page.get_by_label("Model", exact=True)
            options = page.evaluate("[...document.querySelectorAll('datalist option')].map(o => o.value)")
            h.check(area, "the models the sign-in returned are choices for the model field", options == ["made-up-large", "made-up-small"] and model_box.get_attribute("list") is not None, str(options))
            h.check(area, "what was pasted is on no page, address, storage or console", PASTED not in page.evaluate("document.documentElement.innerHTML") and PASTED not in page.url and PASTED not in page.evaluate("JSON.stringify([localStorage, sessionStorage])") and not any(PASTED in m for m in watch.console))
            finishes = [b for k, b in fake.sent if k == "finish"]
            h.check(area, "there was exactly one finish body for each of the four pastes, each carrying the id and the text, and none that no answer was ready for", finishes == [{"id": "made-up-id", "input": PASTED}] * 4 and fake.unexpected == 0, f"{len(finishes)} finish requests, {fake.unexpected} unexpected")
            carriers = [(u, b) for u, b in requests if PASTED in u or PASTED in b]
            h.check(area, "what was pasted left the page in the four finish requests and no other request", len(carriers) == 4 and all(urlparse(u).path == "/api/llm/signin/finish" for u, _ in carriers), str([urlparse(u).path for u, _ in carriers]))
            # After a reload the program says signed in, and the choices come from the models route.
            before = fake.model_calls
            page.reload()
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 3)
            page.get_by_role("button", name="Sign out").wait_for()
            poll(lambda: page.evaluate("document.querySelectorAll('datalist option').length") == 2, 8)
            h.check(area, "after a reload the choices come from the models route", fake.model_calls == before + 1)
            # A sign-out the service did not confirm: our sentence, and the program's line under it as detail.
            fake.signout_message = "Signed out here, but the service did not confirm it (dial tcp 127.0.0.1:9: refused). Disconnect the app in ChatGPT's settings."
            page.get_by_role("button", name="Sign out").click()
            row.get_by_text("Not signed in", exact=True).wait_for()
            note = row.locator(".ui-llm-note")
            h.check(area, "a sign-out the service did not confirm says so in plain words, with the program's line as detail", note.locator(".ui-llm-said > span").inner_text() == "Signed out here; the service did not confirm it." and "dial tcp" in note.locator(".ui-llm-detail").inner_text() and "dial tcp" not in note.locator(".ui-llm-said > span").inner_text(), note.inner_text())
            h.check(area, "the row goes back to Not signed in and the choices go", [k for k, _ in fake.sent][-1] == "signout" and page.evaluate("document.querySelectorAll('datalist option').length") == 0)
            # A sign-in whose model list could not be read: a fixed sentence, the program's error as detail.
            row.get_by_role("button", name="Sign in").click()
            dialog = page.locator("dialog.ui-llm-dialog")
            dialog.wait_for()
            fake.finish[:] = [(200, {"provider": "chatgpt", "signedIn": True, "message": "signed in, but the account's models could not be listed: Get \"https://models.example.test\": dial tcp: lookup models.example.test: no such host"})]
            dialog.get_by_label("Address from the address bar").fill(PASTED)
            dialog.get_by_role("button", name="Finish").click()
            dialog.wait_for(state="detached")
            note = row.locator(".ui-llm-note")
            note.get_by_text("The models could not be listed; type the model name.").wait_for()
            h.check(area, "a model list that could not be read says so in plain words, with the error as detail", "dial tcp" not in note.locator(".ui-llm-said > span").inner_text() and "no such host" in note.locator(".ui-llm-detail").inner_text(), note.inner_text())
            fake.signout_message = "Signed out."
            row.get_by_role("button", name="Sign out").click()
            row.get_by_text("Not signed in", exact=True).wait_for()
            h.check(area, "a plain sign-out says Signed out.", row.locator(".ui-llm-note").inner_text().strip() == "Signed out.", row.locator(".ui-llm-note").inner_text())
            # A pending sign-in from the status reopens at step 2.
            fake.pending["chatgpt"] = {"id": "made-up-id", "provider": "chatgpt", "url": "https://signin.example.test/authorize?client=made-up", "expiresAt": "2099-01-01T00:00:00Z", "notice": fake.NOTICE}
            page.reload()
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 3)
            starts = [k for k, _ in fake.sent].count("start")
            page.locator(".ui-llm-row:visible").get_by_role("button", name="Sign in").click()
            dialog = page.locator("dialog.ui-llm-dialog")
            dialog.wait_for()
            h.check(area, "a pending sign-in reopens the dialog at step 2 without starting another", [k for k, _ in fake.sent].count("start") == starts and page.evaluate("document.activeElement.textContent.startsWith('Sign in there')"))
            page.keyboard.press("Escape")
            dialog.wait_for(state="detached")
            # A pending sign-in that has run out is not reopened: a new one is started.
            fake.pending["chatgpt"] = {"id": "made-up-id", "provider": "chatgpt", "url": "https://signin.example.test/authorize?client=made-up", "expiresAt": "2020-01-01T00:00:00Z", "notice": fake.NOTICE}
            page.reload()
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 3)
            starts = [k for k, _ in fake.sent].count("start")
            page.locator(".ui-llm-row:visible").get_by_role("button", name="Sign in").click()
            dialog = page.locator("dialog.ui-llm-dialog")
            dialog.wait_for()
            h.check(area, "an expired pending sign-in is not reopened: the program is asked for a new one", poll(lambda: [k for k, _ in fake.sent].count("start") == starts + 1, 5) and "has expired" not in dialog.inner_text())
            page.keyboard.press("Escape")
            dialog.wait_for(state="detached")
            # A sign-in that runs out while the dialog is open: Start again beside the line, and Finish is off.
            fake.pending.clear()
            fake.lifetime = 2
            page.reload()  # the page still holds the pending sign-in of the last start, which it would reopen
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 3)
            page.locator(".ui-llm-row:visible").get_by_role("button", name="Sign in").click()
            dialog.wait_for()
            fake.lifetime = 15 * 60
            dialog.locator(".ui-llm-expires").get_by_text("This sign-in has expired. Start again.").wait_for(timeout=8000)
            h.check(area, "when the sign-in runs out the dialog offers Start again beside the line and Finish is off", dialog.locator(".ui-llm-expires").get_by_role("button", name="Start again").count() == 1 and dialog.get_by_role("button", name="Finish").is_disabled())
            starts = [k for k, _ in fake.sent].count("start")
            dialog.locator(".ui-llm-expires").get_by_role("button", name="Start again").click()
            h.check(area, "Start again from the expired line asks for a new sign-in once and Finish works again", poll(lambda: [k for k, _ in fake.sent].count("start") == starts + 1, 5) and poll(lambda: dialog.get_by_role("button", name="Finish").is_enabled(), 5))
            page.keyboard.press("Escape")
            open_llm_step(page, False, 1)
            h.check(area, "no console error in the sign-in walk", not own_errors(watch.console), "; ".join(own_errors(watch.console)[:3]))
        # 4. What the state of the program does to the controls.
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            fake.signed.clear()
            fake.pending.clear()
            fake.clients["gemini"] = False  # the made-up config has a client; the program is made to say it has none
            fake.install(page)
            page.goto(other.base + "/pipeline")
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 4)
            row = page.locator(".ui-llm-row:visible")
            row.wait_for()
            sign = row.get_by_role("button", name="Sign in")
            h.check(area, "Gemini with no client: Sign in is off, with the words beside it", sign.is_disabled() and "Needs a client ID and a client secret first" in row.inner_text() and "SignIn" not in row.inner_text(), row.inner_text())
            h.check(area, "and the words are part of the button's description", sign.get_attribute("aria-describedby").count(" ") == 1)
            # Each refusal of POST /api/llm/test, in the words of labels.json (the program's own 409, 422 and 500 are answered here).
            open_llm_step(page, False, 2)
            button = page.locator(".ui-llm-test")
            button.wait_for()
            result = page.locator(".ui-llm-result")
            if need(h, area, "the test button of an annotator step is on", button, 5000) and poll(lambda: not button.is_disabled(), 5):
                for status, code, sentence in [
                    (409, "busy", "Another test is running. Try again when it ends."),
                    (422, "config_invalid", "The saved config has problems. Fix them, then test."),
                    (500, "config_unreadable", "The program cannot read its config file."),
                ]:
                    page.route("**/api/llm/test", refuse_test(status, code))
                    button.click()
                    # The answer before is a failed result too, so the sentence is what is waited for.
                    said = poll(lambda: result.inner_text().strip() == sentence, 8)
                    h.check(area, f"{status} {code} is said in plain words", said and "path" not in result.inner_text(), result.inner_text())
                    page.unroute("**/api/llm/test")
                    poll(lambda: not button.is_disabled(), 5)
            h.check(area, "no console error beyond the refusals this part provoked", not own_errors(watch.console), "; ".join(own_errors(watch.console)[:3]))
        # The sign-in state cannot be read: words and Try again, and one request for each press, not a storm of them.
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            fake.signed.clear()
            fake.pending.clear()
            calls = []
            page.route("**/api/llm/signin", lambda route: (calls.append(1), route.fulfill(status=500, json={"error": "boom", "message": "made up"}))[1])
            page.goto(other.base + "/pipeline")
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 2)
            row = page.locator(".ui-llm-row:visible")
            row.wait_for()
            appears(row.get_by_role("button", name="Try again"), 10000)
            page.wait_for_timeout(3000)  # the page draws the row again meanwhile, and could ask again each time
            h.check(area, "the sign-in state cannot be read: the row says so and offers Try again", "The sign-in state could not be read." in row.inner_text() and row.get_by_role("button", name="Try again").count() == 1, row.inner_text())
            h.check(area, "and it asked once, not on every draw", len(calls) == 1, str(len(calls)))
            page.unroute("**/api/llm/signin")
            fake.install(page)
            row.get_by_role("button", name="Try again").click()
            row.get_by_text("Not signed in", exact=True).wait_for()
            h.check(area, "Try again reads it and the row is the sign-in row again", row.get_by_role("button", name="Sign in").count() == 1)
            h.check(area, "no console error beyond the 500s this part provoked", not own_errors(watch.console, {"/api/llm/signin": {500}}), "; ".join(own_errors(watch.console, {"/api/llm/signin": {500}})[:3]))
        # Read-only: a test writes nothing, so the button stays on. Signing in and out write the token file, so those stay off, also
        # after the status was read again (the row draws its own button on every change of the status).
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            fake.signed.clear()
            fake.pending.clear()
            fake.signed["openrouter"] = True
            fake.install(page)
            fake.sent.clear()

            def read_only(route):
                body = route.fetch().json()
                body["readOnly"] = {"reason": "made up for this check"}
                route.fulfill(json=body)

            page.route("**/api/status", read_only)
            page.route("**/api/events*", lambda route: route.abort())  # a status that comes by the stream would replace the made-up one (the stream may be lost for 10 s)
            page.goto(other.base + "/pipeline")
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 2)
            button = page.locator(".ui-llm-test")
            button.wait_for()
            h.check(area, "the page says editing is off", poll(lambda: "Editing is off" in page.locator(".ui-editor").inner_text(), 6))
            h.check(area, "and Test connection is still on, because a test writes nothing", poll(lambda: not button.is_disabled(), 5) and page.get_by_label("Model", exact=True).is_disabled())
            row = page.locator(".ui-llm-row:visible")
            row.wait_for()
            sign_out = row.get_by_role("button", name="Sign out")
            sign_out.wait_for()
            def tick_controls():
                # Every second of the wait after a test, the controls are told to draw again, as on a change of the status. This step
                # is not signed in, so the program refuses the test itself and nothing leaves this machine.
                test = page.locator(".ui-llm-test")
                test.wait_for()
                poll(lambda: not test.is_disabled(), 15)
                test.click()
                page.locator(".ui-llm-testbox .hint").first.wait_for(state="visible", timeout=25000)
                page.wait_for_timeout(2500)
                return page.locator(".ui-llm-testbox .hint").first.inner_text()

            counting = tick_controls()
            h.check(area, "the controls were drawn again while the page stayed read-only", counting.startswith("Wait "), counting)
            told = page.locator(".ui-llm-result .ui-llm-said > span").inner_text().strip()
            h.check(area, "a test of a step that is not signed in says so and the way out, not that the key was refused", told == "The program is not signed in to this service. Sign in first.", told)
            said = "Editing is off: made up for this check."
            described = page.evaluate("(() => { const b = document.querySelector('.ui-llm-row:not([hidden]) .ui-llm-signin'); return (b.getAttribute('aria-describedby') || '').split(' ').filter(Boolean).map((id) => (document.getElementById(id) || {}).textContent || ''); })()")
            h.check(area, "editing off: Sign out is off after the status was read again, and the bar's words are its description", sign_out.is_disabled() and said in described, str(described))
            fake.signed["openrouter"] = False
            page.reload()
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 2)
            sign_in = page.locator(".ui-llm-row:visible").get_by_role("button", name="Sign in")
            sign_in.wait_for()
            tick_controls()
            described = page.evaluate("(() => { const b = document.querySelector('.ui-llm-row:not([hidden]) .ui-llm-signin'); return (b.getAttribute('aria-describedby') || '').split(' ').filter(Boolean).map((id) => (document.getElementById(id) || {}).textContent || ''); })()")
            h.check(area, "editing off: Sign in is off after the status was read again, and the bar's words are its description", sign_in.is_disabled() and said in described and len(described) == 2, str(described))
            sign_in.click(force=True)
            page.wait_for_timeout(300)
            h.check(area, "a press on the off Sign in starts no sign-in", not [k for k, _ in fake.sent if k == "start"] and page.locator("dialog.ui-llm-dialog").count() == 0)
            h.shot(page, "llm-read-only")
        # Editing goes off while the sign-in dialog is open: a sign-in writes the token file, so Finish sends nothing and the
        # dialog says why, in the bar's words.
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            fake.signed.clear()
            fake.pending.clear()
            fake.install(page)
            fake.sent.clear()
            page.route("**/api/events*", lambda route: route.abort())  # the status is then read in turns, so the made-up one arrives
            page.goto(other.base + "/pipeline")
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 2)
            sign_in = page.locator(".ui-llm-row:visible").get_by_role("button", name="Sign in")
            sign_in.wait_for()
            poll(lambda: not sign_in.is_disabled(), 8)
            sign_in.click()
            dlg = page.locator("dialog.ui-llm-dialog")
            dlg.wait_for()

            def turned_off(route):
                body = route.fetch().json()
                body["readOnly"] = {"reason": "made up for this check"}
                route.fulfill(json=body)

            page.route("**/api/status", turned_off)
            h.check(area, "editing went off while the sign-in dialog was open", poll(lambda: "Editing is off" in page.locator(".ui-editor").inner_text(), 40))
            dlg.locator("input").fill("made-up-code")
            dlg.get_by_role("button", name="Finish").click()
            poll(lambda: dlg.locator(".ui-llm-err").inner_text().strip())
            told = dlg.locator(".ui-llm-err").inner_text().strip()
            h.check(area, "Finish then sends nothing and the dialog says editing is off, in the bar's words", told == "Editing is off: made up for this check." and not [k for k, _ in fake.sent if k == "finish"], told + " | " + str([k for k, _ in fake.sent]))
            h.shot(page, "llm-dialog-read-only")
        # The form's order and which groups are drawn: a program of its own, because the draft changes here.
        forms = second_harness(h, "llm-form", model.config(), listening=False)
        try:
            check_llm_form(h, forms, area)
        finally:
            forms.program.stop()
        # A page that is on its way to the login page asks the API for nothing but the session (a 401 for the schema is a console error).
        with other.context(signed_in=False) as (ctx, watch):
            page = ctx.new_page()
            asked = []
            page.on("request", lambda r: asked.append(urlparse(r.url).path))
            page.goto(other.base + "/pipeline")
            page.wait_for_url(re.compile(r"/login"), timeout=10000)
            page.wait_for_timeout(1000)
            h.check(area, "signed out, the Pipeline page asks for no schema and no config", not [p for p in asked if p in ("/api/schema", "/api/config")], str(asked))
            h.check(area, "and the login page has no console error", not own_errors(watch.console), "; ".join(own_errors(watch.console)[:3]))
        # A file of the page that is missing is an error of the page, found from the address of the failed load.
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            page.route("**/assets/css/llm.css", lambda route: route.fulfill(status=404, body="missing"))
            page.goto(other.base + "/pipeline")
            page.locator(".ui-steps .ui-step").first.wait_for()
            poll(lambda: page.evaluate("true") and own_errors(watch.console))
            h.check(area, "a missing style file is caught as a console error of the page", any("llm.css" in line for line in own_errors(watch.console)), "; ".join(watch.console[:3]))
    finally:
        model.stop()
        if other:
            other.program.stop()


FORM_ORDER = ["Provider", "Service address", "Model", "Sign in with", "API key", "Key file", "Test connection", "Protocol"]
GROUP_NOTE = "Settings for other providers are shown when that provider is chosen."
LABELS_JS = """(() => [...document.querySelectorAll('.ui-editor .ui-form label, .ui-editor .ui-form legend, .ui-editor .ui-llm-test')]
  .map((e) => e.classList.contains('ui-llm-test') ? 'Test connection' : e.textContent.trim().split('\\n')[0]))()"""
UNNAMED_JS = """(() => {
  const shown = (el) => !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  const bad = [];
  for (const el of document.querySelectorAll('.ui-editor input:not([type=hidden]), .ui-editor select, .ui-editor textarea, .ui-editor button')) {
    if (!shown(el)) continue;
    const name = (el.labels && el.labels.length ? [...el.labels].map((l) => l.textContent).join(' ') : '') || el.getAttribute('aria-label') || (el.tagName === 'BUTTON' ? el.textContent : '') || (el.closest('fieldset') && el.type === 'radio' ? 'x' : '');
    if (!name.trim()) bad.push('no name: ' + el.tagName + ' ' + (el.id || el.className));
    for (const id of (el.getAttribute('aria-describedby') || '').split(' ').filter(Boolean)) if (!document.getElementById(id)) bad.push('no description ' + id + ' on ' + (el.id || el.className));
  }
  return bad;
})()"""


def provider_box(page):
    return page.get_by_label("Provider", exact=True)


def groups_drawn(page):
    # A group that does not apply is in the page and hidden: it takes no room and no focus, and is shown without a new draw.
    return sorted(page.evaluate("[...document.querySelectorAll('.ui-editor fieldset.ui-group:not([hidden])')].map((g) => g.getAttribute('data-key'))"))


def check_llm_form(h, forms, area):
    """The order of the connection fields of a language model step, Test connection after the last of them, and only the groups
    that apply to the chosen Provider and Sign in with: a group holding a value is never hidden."""
    # Phone: the form of a step that points at an OpenAI-compatible address is short, and nothing is unnamed.
    with forms.context("light", "phone") as (ctx, watch):
        page = ctx.new_page()
        page.goto(forms.base + "/pipeline")
        page.locator(".ui-steps .ui-step").first.wait_for()
        open_llm_step(page, True, 1)
        page.locator(".ui-llm-test").wait_for()
        height = page.evaluate("document.querySelector('.ui-editor .ui-form').getBoundingClientRect().height")
        h.check(area, "phone: the form of the OpenAI-compatible step is under 3,000 px tall", height < 3000, f"{height:.0f} px")
        h.check(area, "phone: no group of another provider is drawn, and the line says they come with their provider", groups_drawn(page) == [] and page.locator(".ui-others").count() == 1 and page.locator(".ui-others").inner_text() == GROUP_NOTE, str(groups_drawn(page)))
        h.check(area, "phone: no control loses its label or its description", page.evaluate(UNNAMED_JS) == [], str(page.evaluate(UNNAMED_JS)))
        h.audit(area, page, watch, "language model form on a phone", True)
        h.shot(page, "llm-form-phone")
    with forms.context("light", "desktop") as (ctx, watch):
        page = ctx.new_page()
        page.goto(forms.base + "/pipeline")
        page.locator(".ui-steps .ui-step").first.wait_for()
        open_llm_step(page, False, 1)
        page.locator(".ui-llm-test").wait_for()
        seen = []
        for item in page.evaluate(LABELS_JS):
            if item in FORM_ORDER and item not in seen:
                seen.append(item)
        h.check(area, "the fields come as Provider, Service address, Model, Sign in with, API key, Key file, then Test connection, then Protocol", seen == FORM_ORDER, str(seen))
        h.check(area, "with no Provider chosen no group is drawn", groups_drawn(page) == [])
        # Choose Azure: its group comes, the AWS group does not, and focus stays on the control that was changed.
        box = provider_box(page)
        box.focus()
        box.select_option("azure")
        page.locator(".ui-editor fieldset.ui-group[data-key='Azure']").wait_for(timeout=8000)
        h.check(area, "choosing Azure draws the Azure group and not the AWS group", groups_drawn(page) == ["Azure"], str(groups_drawn(page)))
        h.check(area, "focus stays on the Provider control after the groups were drawn again", page.evaluate("(document.activeElement.closest('[data-path]') || {getAttribute: () => ''}).getAttribute('data-path')") == '["Steps",0,"Filter","LLM","Provider"]', page.evaluate("document.activeElement.outerHTML.slice(0, 100)"))
        h.check(area, "the line about the other providers is under the last drawn group", page.evaluate("(() => { const n = document.querySelector('.ui-others'); const g = document.querySelector('.ui-editor fieldset.ui-group[data-key=Azure]'); return !!n && !!g && g.nextElementSibling === n; })()"))
        h.check(area, "no control loses its label or its description with the Azure group drawn", page.evaluate(UNNAMED_JS) == [], str(page.evaluate(UNNAMED_JS)))
        h.audit(area, page, watch, "language model form with the Azure group", False)
        # Text that is not valid is held in its box with its sentence. A change of Provider shows and hides groups in place,
        # so the text and the sentence are still there afterwards: the form is not drawn again.
        temperature = page.get_by_label("Temperature", exact=True)
        temperature.fill("abc")
        temperature.blur()
        said_under = "(el) => { const f = el.closest('.ui-field'); const e = f && f.querySelector('.field-error'); return e ? e.textContent.trim() : ''; }"
        before = temperature.evaluate(said_under)
        h.check(area, "text that is no number is held in its box with a sentence", temperature.input_value() == "abc" and before != "", before)
        box.select_option("")
        poll(lambda: groups_drawn(page) == [], 8)
        h.check(area, "choosing no Provider again takes the group away", groups_drawn(page) == [], str(groups_drawn(page)))
        h.check(area, "the text that is no number, and its sentence, are still there after the Provider changed", temperature.input_value() == "abc" and temperature.evaluate(said_under) == before, f"{temperature.input_value()!r}, {temperature.evaluate(said_under)!r}")
        temperature.fill("")
        temperature.blur()
        # A setting made through the YAML view is never hidden: the AWS group stays while Azure is chosen. This is the annotator
        # step, which has no stored address that a change of its provider would ask to enter again.
        open_llm_step(page, False, 2)
        page.locator(".ui-llm-row:visible").wait_for()
        h.check(area, "the signed-in step draws its sign-in made beforehand, and no other group", groups_drawn(page) == ["SignIn"], str(groups_drawn(page)))
        page.get_by_role("radio", name="YAML").check()
        text = page.get_by_label("Step YAML")
        text.wait_for()
        shown = text.input_value().rstrip("\n")
        pad = re.match(r" *", shown.split("\n")[-1]).group(0)  # the last setting of the block: the new one is beside it
        text.fill(shown + "\n" + pad + "AWS:\n" + pad + "    Region: us-east-1\n")
        with page.expect_response(lambda r: "/api/draft/ops" in r.url):
            text.blur()
        at_rest(page)
        written = text.input_value()
        page.get_by_role("radio", name="Form").check()
        poll(lambda: groups_drawn(page) == ["AWS", "SignIn"], 8)
        banner = page.locator(".p-banner").inner_text() if page.locator(".p-banner").count() else ""
        h.check(area, "a group that holds a value is drawn although its provider is not chosen", groups_drawn(page) == ["AWS", "SignIn"], f"{groups_drawn(page)} {banner!r} {written!r}")
        # The Provider change is held on its way to the program, to see what the page does until it lands and when it lands.
        # (On this step the change goes out at once: the first step has an address that would be asked for again.)
        waiting = []

        def hold_first(route):
            if not waiting:
                waiting.append(route)
            else:
                route.continue_()

        page.route("**/api/draft/ops", hold_first)
        provider_box(page).select_option("azure")
        page.locator(".ui-editor fieldset.ui-group[data-key='Azure']").wait_for(timeout=8000)
        h.check(area, "choosing Azure then draws Azure and the AWS group stays", groups_drawn(page) == ["AWS", "Azure", "SignIn"], str(groups_drawn(page)))
        for _ in range(80):
            if waiting:
                break
            page.wait_for_timeout(100)
        h.check(area, "the groups were shown before the Provider change was saved", len(waiting) == 1)
        # What is typed while the change is on its way stays in its box, with the cursor, when the change lands: a Provider
        # change is a value like any other and does not draw the form again.
        temperature = page.get_by_label("Temperature", exact=True)
        temperature.focus()
        temperature.type("0.5")
        if waiting:
            with page.expect_response(lambda r: "/api/draft/ops" in r.url) as landed:
                waiting[0].continue_()
            h.check(area, "the Provider change was saved", landed.value.status == 200, str(landed.value.status))
        page.unroute("**/api/draft/ops", hold_first)
        page.wait_for_timeout(500)
        at = page.evaluate("(document.activeElement.closest('[data-path]') || {getAttribute: () => ''}).getAttribute('data-path')")
        h.check(area, "what was typed while the Provider change was on its way is still in its box, with the cursor", temperature.input_value() == "0.5" and at == '["Steps",1,"Annotate","LLM","Temperature"]', f"{temperature.input_value()!r} at {at}")
        h.check(area, "and the groups are as they were", groups_drawn(page) == ["AWS", "Azure", "SignIn"], str(groups_drawn(page)))
        temperature.fill("")
        temperature.blur()
        h.check(area, "no control loses its label or its description with both groups drawn", page.evaluate(UNNAMED_JS) == [], str(page.evaluate(UNNAMED_JS)))
        h.check(area, "no console error", not own_errors(watch.console), "; ".join(own_errors(watch.console)[:3]))
    # What the draft holds now (Azure chosen, an AWS setting) is drawn on a phone too.
    with forms.context("dark", "phone") as (ctx, watch):
        page = ctx.new_page()
        page.goto(forms.base + "/pipeline")
        page.locator(".ui-steps .ui-step").first.wait_for()
        open_llm_step(page, True, 2)
        page.locator(".ui-editor fieldset.ui-group[data-key='Azure']").wait_for()
        h.check(area, "phone, dark: the groups that apply or hold a value are drawn after a reload", groups_drawn(page) == ["AWS", "Azure", "SignIn"], str(groups_drawn(page)))
        h.audit(area, page, watch, "language model form with groups on a phone, dark", True)
        h.shot(page, "llm-form-groups-phone-dark")


DB_MARKER = "MADE-UP-DB-SECRET"  # in the connection string of the config below
SETTINGS_CONFIG = """ACARSProcessorSettings:
  Database:
    Enabled: true
    SQLiteDatabasePath: ./messages.db
    ConnectionString: user:MADE-UP-DB-SECRET@tcp(127.0.0.1:1)/made_up
  ACARSHub:
    ACARS:
      Transport: udp-listen
      Host: 127.0.0.1
      Port: 5550 # swapped by check.py
Digest:
  Schedule: daily
  Send:
    Webhook:
      URL: http://127.0.0.1:9/digest
Steps:
  - Filter:
      Builtin:
        HasText: true
"""


def draft_changes(h, ctx):
    status, body = h.api(ctx, "/api/config")
    return ((body.get("draft") or {}).get("changes") or []) if status == 200 else None


# A value that was never set, shown as a word: Unset, null and undefined anywhere, and Empty when it stands as a value on its
# own (a line, or after "Running: " or "Default: "). A sentence that explains what an empty box does may say Empty.
NO_VALUE = re.compile(r"(?m)\b(?:Unset|null|undefined)\b|(?:^|(?:Running|Default|Current|Draft): )Empty\s*$")


def tab_stops(page, limit=400):
    """Presses Tab through the page and lists what takes focus, as (control, visible focus). Stops when focus leaves, or at
    the limit: then the last stop says so (name "(limit reached)"), so a page with more stops than the walk covers is seen."""
    js = """() => {
      const el = document.activeElement;
      if (!el || el === document.body) return null;
      const box = el.closest('label') || el;
      const looks = (e) => { const s = getComputedStyle(e); return s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) > 0; };
      const name = (el.getAttribute('aria-label') || (el.labels && el.labels[0] && el.labels[0].textContent) || el.textContent || el.id || el.tagName).trim().slice(0, 40);
      // Not under a bar that stays on the screen: what is at the middle of the control, inside the window, is the control.
      const r = box.getBoundingClientRect();
      const x = Math.min(Math.max(r.left + r.width / 2, 0), innerWidth - 1);
      const y = Math.min(Math.max(r.top + r.height / 2, 0), innerHeight - 1);
      const at = document.elementFromPoint(x, y);
      const covered = !!at && at !== el && !box.contains(at) && !at.contains(el);
      return { tag: el.tagName.toLowerCase(), name, visible: looks(el) || looks(box), inMain: !!el.closest('main, header, nav'), off: !!el.closest(':disabled'), covered };
    }"""
    stops = []
    for _ in range(limit):
        page.keyboard.press("Tab")
        info = page.evaluate(js)
        if info is None:
            break
        stops.append(info)
    else:
        stops.append({"tag": "", "name": "(limit reached)", "visible": True, "inMain": False, "off": True})
    return stops


def check_settings(h):
    """The Settings page: This device, every group of program settings, Set at start, Login and access, the keyboard, the
    states (read only, not answering), and on programs of their own the time zone through Apply, a secret, the refusal to
    remove the host the page is open on, and the password."""
    area = "settings"
    with h.visit(area, "/settings", "settings") as opened:
        for o in opened:
            o.page.get_by_role("heading", name="Settings", exact=True).wait_for()
            o.page.wait_for_selector("#set-access")
            o.audit()
            text = o.page.locator("main").inner_text()
            groups = o.page.locator(".ui-settings-group > h2").all_inner_texts()
            expected = ["This device", "Sources", "Messages kept", "Time zone", "Digest", "Database", "Recording", "Privacy and safety", "Log", "Language models", "General", "Set at start", "Login and access"]
            o.check("the groups are This device, then every group of program settings, Set at start and Login and access", groups == expected, str(groups))
            if not o.phone:
                o.check("on a desktop a list of the groups stands beside the form, with the group in view marked", o.page.locator(".s-nav a").all_inner_texts() == expected and o.page.locator('.s-nav a[aria-current="true"]').count() == 1)
            else:
                o.check("on a phone the groups are headings in one column", not o.page.locator(".s-nav").is_visible())
                sections = o.page.locator("details.s-sections")
                first = o.page.evaluate("document.querySelector('.s-host').firstElementChild.classList.contains('s-sections')")
                o.check("on a phone the page starts with a closed Sections list of the same groups as the desktop list", sections.count() == 1 and first and sections.get_attribute("open") is None and sections.locator("a").all_text_contents() == expected, str(sections.locator("a").all_text_contents()))
                sections.locator("summary").click()
                sections.get_by_role("link", name="Login and access").click()
                landed = poll(lambda: o.page.evaluate("(() => { const a = document.activeElement; return !!a && a.tagName === 'H2' && a.textContent === 'Login and access'; })()"), 5)
                o.check("a link of the list moves focus to the heading of the group", landed, o.page.evaluate("document.activeElement && document.activeElement.outerHTML.slice(0, 80)"))
                # The page may still be scrolling smoothly: the heading is read when it has stopped.
                def heading_clear():
                    return o.page.evaluate("""(() => {
                      const hd = document.getElementById('set-access-h').getBoundingClientRect();
                      const bar = document.querySelector('.ui-topbar');
                      const under = bar && getComputedStyle(bar).position !== 'static' ? bar.getBoundingClientRect().bottom : 0;
                      const tabs = document.querySelector('.ui-tabbar, .ui-bottom');
                      const above = tabs && getComputedStyle(tabs).position === 'fixed' ? tabs.getBoundingClientRect().top : innerHeight;
                      return hd.top >= under - 1 && hd.bottom <= above + 1;
                    })()""")
                o.check("after the jump the heading is in view, not under the top bar or the tab bar", poll(heading_clear, 5))
                o.check("the list is closed again after the jump", o.page.locator("details.s-sections").get_attribute("open") is None)
            o.check("no setting is shown as Unset, Empty, null or undefined", not NO_VALUE.search(text), str(NO_VALUE.findall(text)[:3]))
            o.check("hiding owner names is an on or off switch with the schema's explanation", o.page.get_by_role("switch", name="Hide owner names from public receivers").count() == 1 and "Hide the names of aircraft owners and operators from receivers marked Public" in text)
            o.check("keeping partial messages carries a warning that names filters", "Partial messages can change what filters decide" in text)
            o.check("keeping CPDLC acknowledgments explains on and off and recommends off", "Off is recommended" in text and "Turn it on to see which ground instruction" in text)
            o.check("recording says it holds the message text as received, and has its size in megabytes", "nothing taken out" in text and o.page.get_by_label("Recording size (MB)").count() == 1)
            digest = o.page.locator("#set-digest")
            o.check("with the database off the digest is off, with one reason", digest.locator(".ui-set-why").is_visible() and "database" in digest.locator(".ui-set-why").inner_text() and o.page.get_by_label("How often").is_disabled() and digest.locator(".ui-set-why:visible").count() == 1, digest.inner_text()[:200])
            hint = o.page.locator("#set-sources .hint", has_text="The name or address to connect to").first
            o.check("the Address hint of a source says what a person does with it, not the word for the transport", hint.count() == 1 and "transport" not in o.page.locator("#set-sources").inner_text().lower(), o.page.locator("#set-sources .hint").first.inner_text())
            o.check("the sources say what each is doing now", "Listening" in o.page.locator("#set-sources").inner_text() and "Not connected" in o.page.locator("#set-sources").inner_text())
            o.check("every setting shows its default where the value differs, and Reset with it", o.page.locator("#set-sources").get_by_text("Default: ").count() >= 1)
            start = o.page.locator("#set-start").inner_text()
            rows = dict(zip(o.page.locator("#set-start dt").all_inner_texts(), o.page.locator("#set-start dd").all_inner_texts()))
            o.check("Set at start shows the web address and how it was set, in words", "Web address" in start and "127.0.0.1" in start and ("The program's own choice" in start or "Set by a flag" in start), start[:200])
            # The program was started with -c and -listen, so both say they were set by a flag.
            o.check("Set at start says the web address and the config file were set by a flag", "Set by a flag" in rows.get("Web address", "") and "Set by a flag" in rows.get("Config file", ""), str(rows)[:300])
            o.check("the time zone is a list built from the browser, with offsets", o.page.locator(".ui-zones li").count() > 100 and re.search(r"UTC[+\u2212]\d\d:\d\d", o.page.locator(".ui-zones").inner_text()) is not None)
            o.check("a changed setting is not written anywhere before it is changed", draft_changes(h, o.page.context) in ([], None))
    # The theme acts at once, is kept in the browser only, and is not part of the draft.
    with h.context("light", "desktop") as (ctx, watch):
        page = ctx.new_page()
        page.goto(h.base + "/settings")
        page.get_by_role("radio", name=re.compile(r"^Dark")).wait_for(state="attached")
        page.get_by_role("radio", name="Dark").check()
        meta = page.evaluate("document.querySelector('meta[name=color-scheme]').content")
        stored = page.evaluate("localStorage.getItem('bap-theme')")
        h.check(area, "choosing Dark acts at once and is kept in this browser", meta == "dark" and stored == "dark", f"{meta} {stored}")
        h.check(area, "the theme choice is not a draft change", draft_changes(h, ctx) == [])
        page.get_by_role("radio", name=re.compile(r"^System")).focus()
        page.keyboard.press("ArrowDown")
        h.check(area, "the arrow keys move between System, Light and Dark and choose as they go", page.get_by_role("radio", name="Light", exact=True).is_checked() and page.evaluate("localStorage.getItem('bap-theme')") == "light")
        page.get_by_role("radio", name=re.compile(r"^System")).check()
        h.check(area, "System follows the device again", page.evaluate("localStorage.getItem('bap-theme')") is None)
        # The keyboard walks every control of the page, in order, with focus always visible.
        page.reload()
        page.wait_for_selector("#set-access")
        stops = tab_stops(page)
        names = [s["name"] for s in stops]
        h.check(area, "the keyboard walk ended on its own, not at the limit of the check", "(limit reached)" not in names, str(len(stops)))
        h.check(area, "the keyboard reaches the first and the last group", any("System" in n for n in names) and any("Make token" in n for n in names), str(names[:6]) + " ... " + str(names[-4:]))
        h.check(area, "no control that takes focus is under the draft bar or a fixed bar", not [s["name"] for s in stops if s.get("covered")], str([s["name"] for s in stops if s.get("covered")][:5]))
        h.check(area, "every stop of the keyboard has a visible focus", all(s["visible"] for s in stops if not s["off"]), str([s["name"] for s in stops if not s["visible"] and not s["off"]][:5]))
        # A phone-sized read-only page and a page whose program stops answering.
        def read_only(route):
            real = route.fetch()
            route.fulfill(response=real, json={**real.json(), "readOnly": {"reason": "the config folder cannot be written"}})

        page.route("**/api/status", read_only)
        # The event stream also carries the status, and it would put the real one back: it is cut for the few seconds this takes.
        page.route("**/api/events", lambda route: route.abort())
        page.reload()
        page.wait_for_selector("#set-access")
        shown = poll(lambda: "the config folder cannot be written" in page.locator(".s-state").inner_text() and page.get_by_label("Messages queued").is_disabled(), 10)
        h.check(area, "a config that cannot be changed says why and turns the fields off", shown, page.locator(".s-state").inner_text())
        h.check(area, "a config that cannot be written does not switch off Login and access: the login file is its own", page.evaluate("[...document.querySelectorAll('#set-access button[type=submit]')].length >= 3 && [...document.querySelectorAll('#set-access button[type=submit]')].every((b) => !b.disabled)"))
        h.shot(page, "settings-readonly")
        page.unroute("**/api/status")
        page.unroute("**/api/events")
        # The program cannot write its login file: the access routes answer 409 readonly, and the form says why in words.
        def refuse_write(route):
            if route.request.method == "POST":
                route.fulfill(status=409, content_type="application/json", body=json.dumps({"error": "readonly", "reason": "auth.json cannot be written."}))
            else:
                route.continue_()

        page.route("**/api/access", refuse_write)
        page.reload()
        page.wait_for_selector("#set-access")
        page.get_by_role("button", name="Save names").click()
        said = page.locator("#set-access .ui-set-msg", has_text="cannot change this now")
        h.check(area, "a read-only answer of the access routes is said under the form, with one full stop", appears(said.first, 5000) and said.first.inner_text() == "The program cannot change this now: auth.json cannot be written.", said.first.inner_text() if said.count() else "(nothing said)")
        page.unroute("**/api/access")
    # A phone: the keyboard never lands under the tab bar, nothing scrolls sideways at 320 px, and motion is left out when asked.
    with h.context("light", "phone", reduced_motion="reduce") as (ctx, watch):
        page = ctx.new_page()
        page.goto(h.base + "/settings")
        page.wait_for_selector("#set-access")
        stops = tab_stops(page)
        h.check(area, "phone: no control that takes focus is under the tab bar", not [s["name"] for s in stops if s.get("covered")], str([s["name"] for s in stops if s.get("covered")][:5]))
        page.set_viewport_size({"width": 320, "height": 700})
        at_rest(page)
        h.check(area, "at 320 px nothing scrolls sideways", page.evaluate("document.documentElement.scrollWidth <= document.documentElement.clientWidth"), str(page.evaluate("document.documentElement.scrollWidth")))
        h.check(area, "with reduced motion the page does not scroll smoothly", page.evaluate("matchMedia('(prefers-reduced-motion: reduce)').matches && getComputedStyle(document.documentElement).scrollBehavior !== 'smooth'"))
    # A program of its own: a secret setting, the time zone through Apply, the refusal to remove this host, the password.
    other = second_harness(h, "settings-db", SETTINGS_CONFIG)
    try:
        with other.visit(area, "/settings", "settings-db", themes=["light", "dark"], sizes=("desktop", "phone")) as opened:
            for o in opened:
                o.page.wait_for_selector("#set-access")
                o.audit()
                db = o.page.locator("#set-database")
                o.check("with this config too, no setting is shown as Unset, Empty, null or undefined", not NO_VALUE.search(o.page.locator("main").inner_text()))
                o.check("a secret setting shows Set and no box with its value", "Set" in db.inner_text() and db.locator('input[type="password"]:visible').count() == 0 and DB_MARKER not in o.page.content())
                o.check("with the database on the digest is on and shows its receiver", o.page.get_by_label("How often").is_enabled() and o.page.locator("#set-digest").get_by_text("Webhook").count() >= 1)
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(other.base + "/settings")
            page.wait_for_selector("#set-time")
            def zone_abbr(zone):
                """The short name the browser gives a zone now (UTC, CST in winter, CDT in summer): the page uses the same one."""
                return page.evaluate("(z) => new Intl.DateTimeFormat('en-US', { timeZone: z, timeZoneName: 'short' }).formatToParts(new Date()).find((p) => p.type === 'timeZoneName').value", zone)

            def times_on_page():
                return page.locator("main time.ui-time").all_inner_texts()

            running_zone = other.api(ctx, "/api/status")[1].get("timezone") or "UTC"
            old_abbr, new_abbr = zone_abbr(running_zone), zone_abbr("America/Chicago")
            before = page.locator(".ui-zone-now").inner_text()
            h.check(area, "before the change every time is in the running zone", old_abbr in before and new_abbr not in before, before)
            page.get_by_label("Filter zones").fill("chicago")
            page.get_by_role("radio", name=re.compile(r"Chicago")).check()
            changes = []
            for _ in range(40):
                changes = draft_changes(other, ctx) or []
                if changes:
                    break
                time.sleep(0.2)
            h.check(area, "changing the time zone adds one draft change", len(changes) == 1 and changes[0]["path"] == ["ACARSProcessorSettings", "Timezone"], str(changes))
            page.locator("#set-time .ui-running").first.wait_for()
            h.check(area, "the page marks it as changed in the draft, with the running zone and Revert", "Draft:" in page.locator("#set-time").inner_text() and page.get_by_role("button", name="Revert").count() >= 1)
            h.check(area, "the list keeps its filter and its place while the draft answer is drawn", page.get_by_label("Filter zones").input_value() == "chicago")
            page.get_by_role("button", name="Revert").first.click()
            h.check(area, "Revert takes the draft away and focus stays in the zone", poll(lambda: not (draft_changes(other, ctx) or []), 10) and poll(lambda: page.evaluate("!!document.activeElement && !!document.activeElement.closest('#set-time')"), 5))
            page.get_by_label("Filter zones").fill("chicago")
            page.get_by_role("radio", name=re.compile(r"Chicago")).check()
            poll(lambda: draft_changes(other, ctx), 10)
            page.locator("#set-time .ui-running").first.wait_for()
            drafted = page.locator(".ui-zone-now").inner_text()
            h.check(area, "until Apply every time still follows the running zone", old_abbr in drafted and new_abbr not in drafted, drafted)
            # The Messages page keeps to the running zone too: one made-up message gives it a time to show.
            source_line = page.locator("#set-sources .ui-set-live").first
            before_line = source_line.inner_text()
            other.program.send_udp(made_up_line("MADE UP SETTINGS ZONE MESSAGE"))
            poll(lambda: other.api(ctx, "/api/messages")[1].get("messages"), 20)
            # What a source is doing is live: the count on the Settings page follows the message, with no reload.
            poll(lambda: "1 received" in source_line.inner_text(), 15)
            h.check(area, "the line of a source follows the traffic without a reload", "0 received" in before_line and "1 received" in source_line.inner_text(), f"{before_line!r} then {source_line.inner_text()!r}")
            msgs = ctx.new_page()
            msgs.goto(other.base + "/messages")
            msgs.wait_for_selector("main time.ui-time", timeout=20000)
            seen = msgs.locator("main time.ui-time").all_inner_texts()
            head = msgs.locator(".ui-zone-link").first.inner_text()
            h.check(area, "the zone beside a time links to the Time zone group of Settings", msgs.locator(".ui-zone-link").first.get_attribute("href") == "/settings#set-time", str(msgs.locator(".ui-zone-link").first.get_attribute("href")))
            h.check(area, "before Apply the times of the Messages page are in the running zone", len(seen) >= 1 and old_abbr in head and new_abbr not in head and not any("(" in t for t in seen), f"{head} {seen[:3]}")
            applied = page.evaluate("""async () => { const m = await import('/assets/js/api.js'); const c = await m.api.config(); return await m.api.apply(c.draft.rev); }""")
            h.check(area, "Apply takes the draft", bool(applied and applied.get("apply")), str(applied))
            ok = poll(lambda: other.api(ctx, "/api/status")[1].get("timezone") == "America/Chicago", 40)
            h.check(area, "after Apply the program runs in the new zone", ok)
            h.check(area, "after Apply the Time now line shows the new zone", poll(lambda: new_abbr in page.locator(".ui-zone-now").inner_text(), 15), page.locator(".ui-zone-now").inner_text())
            now = page.locator(".ui-zone-now").inner_text()
            h.check(area, "after Apply the Time now line is in the new zone with UTC in brackets", new_abbr in now and re.search(r"\([^)]*\d\d:\d\d:\d\d UTC\)", now) is not None, now)
            msgs.reload()
            msgs.wait_for_selector("main time.ui-time", timeout=20000)
            seen = msgs.locator("main time.ui-time").all_inner_texts()
            head = msgs.locator(".ui-zone-link").first.inner_text()
            h.check(area, "after Apply the times of the Messages page are in the new zone, with UTC in brackets", len(seen) >= 1 and new_abbr in head and all("(" in t for t in seen), f"{head} {seen[:3]}")
            msgs.close()
            every = times_on_page()
            h.check(area, "after Apply every time on the Settings page is in the new zone, and none in the old one", len(every) >= 1 and all(new_abbr in t and "(" in t for t in every), str(every))
            # The page draws the zone again when the news of the new run reaches it: on a busy machine that is not at once.
            settled = poll(lambda: "Current:" in page.locator("#set-time").inner_text(), 15)
            h.check(area, "after Apply the page has no draft left and the zone is the running one", draft_changes(other, ctx) == [] and settled, page.locator("#set-time").inner_text()[:80])
            # A read of the config that is answered late, with what was true before the new run started, is not the
            # page's last word. The Apply button makes the page ask at once; every such read is held here until the page
            # was told of the new run, as a busy machine holds it, and is then given the answer from before Apply (the
            # draft still there, the old value running). The page must end on what runs now, with no draft left on it.
            queued = page.get_by_label("Messages queued")
            was = queued.input_value()
            queued.fill("777")
            page.keyboard.press("Tab")
            poll(lambda: draft_changes(other, ctx), 10)
            page.locator("main h1").first.click()  # focus out of the boxes: the changed setting is drawn with its Running line
            running_line = page.locator('.ui-field[data-key="MessageQueueSize"] .ui-running:not(.ui-default)')
            running_line.first.wait_for()
            stale = ctx.request.get(other.base + "/api/config")
            run_before = other.api(ctx, "/api/status")[1]["run"]["id"]
            holding, held = [True], []

            def hold(route):
                if holding[0] and route.request.method == "GET":
                    held.append(route)
                else:
                    route.continue_()

            new_run = False
            marks = -1

            def release():
                # Every held read is answered (once) with the answer from before Apply, and later ones go through.
                holding[0] = False
                while held:
                    route = held.pop(0)
                    try:
                        route.fulfill(response=stale)
                    except Exception:
                        pass

            page.route("**/api/config", hold)
            try:
                page.locator("button:visible", has_text="Apply draft").first.click()
                for _ in range(200):
                    now = other.api(ctx, "/api/status")[1]
                    if now["run"]["id"] != run_before and now["run"]["state"] == "running":
                        new_run = True
                        break
                    page.wait_for_timeout(200)
                told = told_applied(page)  # an answer let go before that is not the last one: the news still makes the page ask
                poll(lambda: page.evaluate("true") and held, 15)
                held_count = len(held)
                release()
                page.wait_for_timeout(1000)  # one short settle, then wait for the page to end where it should (a loaded machine is slow)
                settled = poll(lambda: running_line.count() == 0 and queued.input_value() == "777", 15)
                marks = running_line.count()
            finally:
                release()
                try:
                    page.unroute("**/api/config", hold)
                except Exception:
                    pass
            bar = " ".join(page.locator(".ui-draftbar:visible").all_inner_texts())
            h.check(
                area, "a late answer from before the new run is not the page's last word",
                was != "777" and new_run and told and held_count >= 1 and queued.input_value() == "777" and marks == 0 and not (draft_changes(other, ctx) or []),
                f"new run {new_run}, told {told}, held {held_count}, settled {settled}, the box shows {queued.input_value()!r} (was {was!r}), draft marks {marks}",
            )
            h.check(area, "after it the draft bar shows no draft either", "Draft" not in bar, bar[:80])
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(other.base + "/settings")
            page.wait_for_selector("#set-access")
            # A typed value that is not valid is kept in its box with its sentence, tied to the box, and never sent.
            box = page.get_by_label("Messages queued")
            box.fill("abc")
            page.keyboard.press("Tab")
            invalid = poll(lambda: box.get_attribute("aria-invalid") == "true", 5)
            described = box.get_attribute("aria-describedby") or ""
            said = page.evaluate("(ids) => ids.split(' ').map((i) => (document.getElementById(i) || {}).textContent || '').join(' ')", described)
            h.check(area, "a typed value that is not valid is marked invalid, its sentence tied to the box, and kept in it", invalid and "whole number" in said and box.input_value() == "abc", said)
            h.check(area, "the box that is not valid is not in the draft", not (draft_changes(other, ctx) or []))
            # Sign out ends this browser's session, and Back does not bring the page back. A session of its own is made for it.
            with other.context(signed_in=False) as (c2, w2):
                c2.request.post(other.base + "/api/login", data={"password": PASSWORD})
                p2 = c2.new_page()
                p2.goto(other.base + "/settings")
                p2.wait_for_selector("#set-access")
                p2.get_by_role("button", name="Sign out").click()
                h.check(area, "Sign out goes to the login", goes_to(p2, r"/login", 10000), p2.url)
                p2.go_back()
                goes_to(p2, r"/login", 10000)
                h.check(area, "Back after Sign out does not show the Settings page", "Change password" not in p2.content() and not p2.url.endswith("/settings"), p2.url)
            # The login page and the change-password form carry the same hidden user name, so a password manager keeps one entry.
            probe_js = "(() => { const i = document.querySelector('input[name=username]'); return i ? [i.value, i.autocomplete, i.classList.contains('visually-hidden'), i.hidden, i.readOnly] : null; })()"
            with other.context(signed_in=False) as (c3, w3):
                p3 = c3.new_page()
                p3.goto(other.base + "/login")
                p3.wait_for_selector("input[name=username]", state="attached")
                on_login = p3.evaluate(probe_js)
            on_settings = page.evaluate(probe_js)
            h.check(area, "the change-password form carries the same user name as the login page, hidden the same way", on_login is not None and on_login == on_settings and bool(on_login[0]) and on_login[1] == "username" and on_login[2] and not on_login[3], f"{on_login} {on_settings}")
            # Login and access.
            area_box = page.get_by_label("Allowed host names")
            h.check(area, "the allowed host names list holds the name the page was set up on", other.base.split("//")[1].split(":")[0] in area_box.input_value(), area_box.input_value())
            # An address is allowed without the list, so it can go from the page that is open at it.
            area_box.fill("")
            page.get_by_role("button", name="Save names").click()
            saved = appears(page.get_by_text("Host names saved."), 8000)
            status, view = other.api(ctx, "/api/access")
            h.check(area, "the address the page is open at can be taken off the list", saved and status == 200 and not view["allowedHosts"], str(view))
            # A saved name is not lost to a later save: what the page holds is what the program holds, also after the page took a draft change.
            mine = other.base.split("//")[1].split(":")[0]
            area_box.fill(mine + "\nextra.example.test")
            page.get_by_role("button", name="Save names").click()
            h.check(area, "a host name is saved and said", appears(page.get_by_text("Host names saved."), 8000) and poll(lambda: "extra.example.test" in other.api(ctx, "/api/access")[1]["allowedHosts"], 8))
            # A name is allowed by the list alone, so the page that is open at it keeps it there.
            with other.context(signed_in=False) as (c4, w4):
                p4 = c4.new_page()
                named = other.base.replace(mine, "extra.example.test")
                p4.goto(named + "/login")
                p4.get_by_label("Password", exact=True).fill(PASSWORD)
                p4.get_by_role("button", name=re.compile(r"^(Log in|Please wait)$")).click()
                goes_to(p4, r"/pipeline", 10000)
                p4.goto(named + "/settings")
                sent = []
                p4.on("request", lambda r: sent.append(r.url) if r.method == "POST" and r.url.endswith("/api/access") else None)
                p4.get_by_label("Allowed host names").fill(mine)
                p4.get_by_role("button", name="Save names").click()
                err = p4.locator("#set-access .field-error")
                err.first.wait_for()
                h.check(area, "removing the name the page is open at is refused with a sentence", "This page is open at extra.example.test" in err.first.inner_text(), err.first.inner_text())
                h.check(area, "the page refuses it before it asks the program", not sent, str(sent))
            status, view = other.api(ctx, "/api/access")
            h.check(area, "the refused change is not saved", "extra.example.test" in view["allowedHosts"], str(view))
            page.get_by_label("Messages queued").fill("1234")
            page.keyboard.press("Tab")
            poll(lambda: draft_changes(other, ctx), 10)
            h.check(area, "the saved host name is still in the box after the page took a draft change", "extra.example.test" in area_box.input_value(), area_box.input_value())
            area_box.fill(mine + "\nextra.example.test\nsecond.example.test")
            page.get_by_role("button", name="Save names").click()
            poll(lambda: "second.example.test" in (other.api(ctx, "/api/access")[1].get("allowedHosts") or []), 8)
            saved_hosts = other.api(ctx, "/api/access")[1].get("allowedHosts") or []
            h.check(area, "saving a second name keeps the first", "extra.example.test" in saved_hosts and "second.example.test" in saved_hosts, str(saved_hosts))
            # Another tab changes the list. This page takes it at the next resync, unless the box is the person's.
            other_tab = ctx.new_page()
            other_tab.goto(other.base + "/settings")
            other_tab.wait_for_selector("#set-access")

            def hosts_elsewhere(extra):
                names = other.api(ctx, "/api/access")[1].get("allowedHosts") or []
                return other_tab.evaluate("async (names) => { const m = await import('/assets/js/api.js'); return (await m.api.setAccess({ allowedHosts: names })).allowedHosts; }", names + [extra])

            # The program sends a resync event first on every connection and whenever it dropped updates for a client. The page
            # keeps its event stream where the check can reach it, and the check sends that event through it.
            page.add_init_script("(() => { const Native = window.EventSource; window.__sources = []; window.EventSource = class extends Native { constructor(...a) { super(...a); window.__sources.push(this); } }; })()")
            page.reload()
            page.wait_for_selector("#set-access")

            def resync():
                with page.expect_request(lambda r: r.method == "GET" and r.url.endswith("/api/access"), timeout=15000):
                    page.evaluate("window.__sources[window.__sources.length - 1].dispatchEvent(new MessageEvent('resync', { data: 'null' }))")

            changed_mark = page.locator("#set-access .ui-set-msg:visible", has_text="changed elsewhere")
            page.evaluate("document.activeElement && document.activeElement.blur()")
            hosts_elsewhere("outside-one.example.test")
            resync()
            h.check(area, "a host name added elsewhere shows in a box nobody has touched, after a resync", poll(lambda: "outside-one.example.test" in area_box.input_value(), 10), area_box.input_value())
            h.check(area, "a box that took the new list is not marked", changed_mark.count() == 0)
            area_box.fill(area_box.input_value() + "\nmine-typed.example.test")
            # Focus goes elsewhere, so the box is kept for its unsaved text and not for being focused.
            page.evaluate("document.activeElement && document.activeElement.blur()")
            hosts_elsewhere("outside-two.example.test")
            resync()
            h.check(area, "a box with unsaved text keeps the text and is marked as changed elsewhere, with Load", appears(changed_mark.first, 10000) and "mine-typed.example.test" in area_box.input_value() and "outside-two.example.test" not in area_box.input_value(), area_box.input_value())
            page.get_by_role("button", name="Load", exact=True).click()
            h.check(area, "Load shows the saved list, and the mark goes", "outside-two.example.test" in area_box.input_value() and "mine-typed.example.test" not in area_box.input_value() and changed_mark.count() == 0, area_box.input_value())
            other_tab.close()
            page.get_by_role("button", name="Make token").click()
            page.get_by_label("New metrics token").wait_for()
            h.check(area, "a new metrics token is shown once, and the state says Set", len(page.get_by_label("New metrics token").input_value()) > 16 and "Set" in page.locator("#set-access .ui-secret-state").inner_text())
            h.shot(page, "settings-access")
            rule_ids = (page.get_by_label("New password", exact=True).get_attribute("aria-describedby") or "").split()
            rule_text = " ".join(page.evaluate("(ids) => ids.map((i) => (document.getElementById(i) || {}).textContent || '')", rule_ids))
            h.check(area, "the length rule is on the page and tied to the new password boxes before anything is typed", "12 to 256 characters" in rule_text and page.get_by_label("Repeat new password").get_attribute("aria-describedby") == " ".join(rule_ids), rule_text)
            page.get_by_label("Current password").fill("not the password at all")
            page.get_by_label("New password", exact=True).fill("a different made up password 7")
            page.get_by_label("Repeat new password").fill("a different made up password 7")
            page.get_by_role("button", name="Change password").click()
            h.check(area, "a wrong current password is said in words", appears(page.get_by_text("The current password is not right."), 8000))
            h.check(area, "after a refusal the password boxes are empty again", all(page.get_by_label(name, exact=exact).input_value() == "" for name, exact in [("Current password", False), ("New password", True), ("Repeat new password", False)]))
            page.get_by_label("Current password").fill(PASSWORD)
            page.get_by_label("New password", exact=True).fill("a different made up password 7")
            page.get_by_label("Repeat new password").fill("something else entirely 99")
            page.get_by_role("button", name="Change password").click()
            h.check(area, "two different new passwords are said in words", poll(lambda: page.get_by_text("The two new passwords are not the same.").count() == 1, 5))
            page.get_by_label("Repeat new password").fill("a different made up password 7")
            h.check(area, "the password boxes carry the right autocomplete values", page.get_by_label("Current password").get_attribute("autocomplete") == "current-password" and page.get_by_label("New password", exact=True).get_attribute("autocomplete") == "new-password")
            page.get_by_role("button", name="Change password").click()
            page.get_by_text("Password changed.").first.wait_for()
            h.check(area, "a changed password is said in the live region too", poll(lambda: "Password changed." in page.locator("#ui-live").inner_text(), 3))
            # The program stops answering: the fields are off and what was typed is kept. This is last, as it stops the program.
            page = ctx.new_page()
            page.goto(other.base + "/settings")
            page.wait_for_selector("#set-access")
            box = page.get_by_label("Messages queued")
            box.fill("1234")
            other.program.stop()
            page.locator(".ui-topbar-status", has_text="Program not answering").wait_for(timeout=20000)
            poll(lambda: page.locator(".s-fields").is_disabled(), 5)
            h.check(area, "when the program stops answering the fields are off and what was typed is kept", box.is_disabled() and box.input_value() == "1234" and "not answering" in page.locator(".s-state").inner_text())
            h.shot(page, "settings-offline")
    finally:
        # Every context of this program has been open by now (the zone, the access and the offline ones): none of the
        # answers or files its pages loaded holds the secret setting's value. Read once, before the program stops.
        leaked = [u for w in other.watches for u, body in w.bodies if DB_MARKER in body]
        h.check(area, "no answer or file any page of this program loaded holds the secret setting's value", not leaked and any(w.bodies for w in other.watches), ", ".join(leaked[:3]))
        other.program.stop()

def made_up_line(text, label="H1", tail=".N00001"):
    """One made-up ACARS line, as a decoder would send it over UDP."""
    return json.dumps({
        "timestamp": time.time(), "station_id": "TEST-STATION", "channel": 1, "freq": 131.55, "level": -12.5, "error": 0,
        "mode": "2", "label": label, "block_id": "3", "ack": False, "tail": tail, "flight": "XX0001", "msgno": "M01A",
        "text": text, "assstat": "made up", "app": {"name": "made-up-decoder", "ver": "0.0"},
    })


def check_api(h):
    """What the interface depends on, asked the way a script would: a session is needed, markup stays data."""
    area = "api"
    with h.context(signed_in=False) as (ctx, _):
        status, body = h.api(ctx, "/api/status")
        h.check(area, "no session: /api/status is 401", status == 401, str(status))
    with h.context() as (ctx, _):
        status, body = h.api(ctx, "/api/status")
        h.check(area, "session: /api/status answers with the sources", status == 200 and len(body["sources"]) == 3, str(status))
        # Feed the made-up messages: they must come back as JSON strings, and no page may turn them into markup.
        for text in XSS_TEXTS:
            line = made_up_line(text)
            h.program.send_udp(line)
        deadline = time.time() + 10
        got = 0
        while time.time() < deadline and got < len(XSS_TEXTS):
            _, body = h.api(ctx, "/api/status")
            got = body["counts"]["received"]
            time.sleep(0.2)
        h.check(area, "the made-up messages with markup in their text were received", got >= len(XSS_TEXTS), str(got))
    check_source_connecting(h)


# Windows: with this option set on a listening socket before bind and listen, the system does not complete a handshake
# until the program calls accept(), so a dial waits (a probe dial with a 1 s timeout times out, a patient dial was still
# pending after 8 s, and it connected in 0.02 s when accept() was called: measured on Windows 11). Without it, a dial to a
# listener whose queue is full is refused after about 2 s there, which is too short to look at. Not in the socket module.
SO_CONDITIONAL_ACCEPT = 0x3002


def check_source_connecting(h):
    """A source whose first attempt is under way says "connecting", the top bar says so at once, and nothing is drawn as
    down until the attempt has ended. The listener is set up first, so that a dial to it is held. A second program
    starts on a source that listens, and its page is open before that source is changed, through a draft and Apply as
    from Settings, into one that dials the held listener: the new run's first dial is the held one, and the page sees
    all of it. The check then lets a dial through and waits for "connected".

    The page is open first because a held dial can be short: on Windows the program gives up a loopback dial that is
    not answered after about a second, and a page opened after the program started missed it on a busy machine."""
    area = "api"
    port = free_port()
    windows = sys.platform == "win32"
    other = None
    held = []
    server = socket.socket()
    try:
        server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        if windows:
            server.setsockopt(socket.SOL_SOCKET, SO_CONDITIONAL_ACCEPT, 1)
        server.bind(("127.0.0.1", port))
        if windows:
            server.listen(5)
        else:
            # The kernel's queue alone completes a handshake, so nothing accepts. With the queue full, the kernel drops the
            # next SYN and the dial waits.
            server.listen(1)
            for _ in range(100):
                filler = socket.socket()
                filler.settimeout(0.3)
                try:
                    filler.connect(("127.0.0.1", port))
                except OSError:
                    filler.close()
                    break
                held.append(filler)
        # One probe dial decides whether a dial can be held: only a timeout is a held dial.
        probe = socket.socket()
        probe.settimeout(1.0)
        try:
            probe.connect(("127.0.0.1", port))
            verdict = "the dial was completed at once"
        except (socket.timeout, TimeoutError):
            verdict = None
        except ConnectionRefusedError:
            verdict = "the dial was refused"
        except OSError as err:
            verdict = f"the dial failed: {err!r}"
        finally:
            probe.close()
        h.check(area, "a dial to the listener can be held", verdict is None, verdict or "")
        if verdict is not None:
            return
        # One source only. The made-up config's other sources are really up or down, and the bar draws their words and
        # marks beside this one's: a source that is really not connected would be taken for this one's alert.
        other = second_harness(h, "source-connecting", EMPTY_CONFIG)
        with other.context() as (ctx, _):
            page = ctx.new_page()
            page.goto(other.base + "/pipeline")
            bar = page.locator(".ui-topbar-status")
            bar.wait_for()
            if not poll(lambda: "ACARS connected" in bar.inner_text(), 30):
                h.check(area, "the top bar says the listening source is up before it is changed", False, bar.inner_text())
                return
            states, connecting_seen, wrong = [], [], []
            ended = False

            def state_now():
                # While the run starts again the status may list no source.
                _, body = other.api(ctx, "/api/status")
                return next((s["state"] for s in (body.get("sources") or []) if s["key"] == "ACARS"), None)

            def alert_drawn():
                return bar.locator(".ui-bad").count() > 0 or bar.locator("use[href$='#i-alert']").count() > 0

            def look():
                nonlocal ended
                before = state_now()
                said = bar.inner_text()
                drawn = alert_drawn()
                after = state_now()
                if before == "connecting" and after == "connecting":
                    # The page may be a poll behind the status, so only a bar that says "connecting" counts as a sample.
                    # The alert mark is only wrong before the first attempt has ended: a retry may draw it.
                    if "ACARS not connected" in said or (drawn and not ended):
                        wrong.append(said)
                    elif said.strip().endswith("ACARS connecting"):
                        connecting_seen.append(said)
                # An attempt has ended once the state is connected or disconnected after it said connecting; a state from
                # before the dial began (the run that listened, or the run starting again) is not that.
                if before in ("connected", "disconnected") and "connecting" in states:
                    ended = True
                states.append(before)
                return before

            source = ["ACARSProcessorSettings", "ACARSHub", "ACARS"]
            made = draft_ops(other, ctx, [{"op": "set", "path": source + ["Transport"], "value": "tcp"}, {"op": "set", "path": source + ["Port"], "value": port}])
            h.check(area, "a draft that makes the source dial the held listener is accepted", made == 200, str(made))
            _, config = other.api(ctx, "/api/config")
            applied = ctx.request.post(other.base + "/api/apply", data={"rev": config["draft"]["rev"]}).status if config.get("draft") else 0
            h.check(area, "the draft is applied", applied in (200, 202), str(applied))
            # The new run's first dial is held: the status says connecting, and the bar must say so, in the neutral mark.
            poll(lambda: look() == "connecting" and len(connecting_seen) >= 3, 20)
            h.check(area, "the status said 'connecting' while the first dial was held", "connecting" in states, str(states[-5:]))
            h.check(area, "the top bar said 'ACARS connecting' while the status said connecting", len(connecting_seen) >= 1, f"{len(connecting_seen)} samples, bar {bar.inner_text()!r}")
            h.check(area, "the top bar never said 'not connected' nor drew the alert mark while the status said 'connecting'", not wrong, str(wrong))

            # Let a dial through. On Windows a pending dial completes at accept(); one that was given up is followed by
            # the program's next try, which comes later each time (1 s, 2 s, 4 s on). Elsewhere the queue is emptied and
            # the dial completes at the kernel's next SYN retransmission, which can be several seconds on.
            server.settimeout(0.2)

            def let_through():
                try:
                    held.append(server.accept()[0])
                except OSError:
                    pass
                return look() == "connected"

            poll(let_through, 20)
            api_said = time.time()
            bar_said = poll(lambda: re.search(r"\bACARS(, VDL2)? connected", bar.inner_text()) is not None, 3)
            h.check(area, "the program's source connected once its listener took the dial", bool(states) and states[-1] == "connected", str(states[-5:]))
            h.check(area, "the top bar says ACARS is connected within 3 s of the status saying so", bar_said, f"{bar.inner_text()!r} after {time.time() - api_said:.1f} s")
    finally:
        for sock in held:
            sock.close()
        server.close()
        if other is not None:
            other.program.stop()


DIALOG_CONFIG = EMPTY_CONFIG + """Steps:
  - Send:
      JSONLines:
        Path: ./out.jsonl
  - Send:
      Webhook:
        URL: http://127.0.0.1:9/hook
  - Filter:
      LLM:
        URL: http://127.0.0.1:9/v1
        Model: made-up-model
        UserPrompt: Is the message about a made-up topic?
"""
# Made-up files that exist already in the config folder of the program: a path that names one asks for the password.
DIALOG_FILES = {"existing.jsonl": "made-up line\n", "taken.jsonl": "made-up line\n"}
BASE_CONFIG = EMPTY_CONFIG + """Steps:
  - Filter:
      Builtin:
        HasText: true
  - Send:
      JSONLines:
        Path: ./out.jsonl
  - Send:
      Webhook:
        URL: http://127.0.0.1:9/hook
"""
NOT_THE_PASSWORD = "not the made-up password"  # a wrong password, typed into the dialog
REFERENCE_SENTENCE = "This value is read from an environment variable or a file when the program runs. Enter your password to save it, or enter the value itself."
EXISTS_SENTENCE = "That file exists already. Enter your password to write to it, or choose a new name."
# What the page says of a refusal the check provokes: 422 for a reference or a file, 403 for a wrong password.
PASSWORD_REFUSALS = {"/api/draft/ops": {403, 422}}


def password_dialog(page):
    return page.locator("dialog.ui-password")


def ask_for_reference(h, area, page, label, value, tag):
    """Types a reference into the Webhook address box of the open step and leaves the box. True when the dialog opens."""
    box = page.get_by_label("Webhook address", exact=True)
    if not box.is_visible():
        # The address is a stored secret: its box is behind Replace until it is opened.
        page.get_by_role("button", name="Replace").click()
    box.fill(value)
    page.keyboard.press("Tab")
    return need(h, area, f"{label}: {tag}: a reference opens the password dialog", password_dialog(page))


def check_password(h):
    """The password dialog of the forms. A program of its own has a JSON Lines step, a webhook and a language model step, and
    two files that exist already. A reference, a file that exists and a key file ask for the password; a wrong one is said
    in the dialog; a file that was confirmed stays confirmed in its draft; the Settings page asks too. Another program
    shows that a value typed before another tab applied a different config is not written to a step that took its number."""
    area = "password"
    other = None
    try:
        other = second_harness(h, "password", DIALOG_CONFIG, files=DIALOG_FILES, listening=False)
        draft = other.program.folder / "config.draft.yaml"
        # 1. The dialog in every theme and size, with focus kept inside it, and 320 px.
        with other.visit(area, "/pipeline", "password-dialog") as opened:
            for o in opened:
                o.page.locator(".ui-steps .ui-step").first.wait_for()
                open_llm_step(o.page, o.phone, 2)
                if not ask_for_reference(h, area, o.page, o.label, "${MADE_UP_NAME}", "dialog"):
                    continue
                dlg = password_dialog(o.page)
                text = dlg.inner_text()
                o.check("the dialog says Enter your password, then the program's sentence, then the setting", text.index("Enter your password") < text.index(REFERENCE_SENTENCE) < text.index("Webhook address in step 2"), text)
                o.check("a label above the box, a Save button and a Cancel button", dlg.get_by_label("Password", exact=True).is_visible() and dlg.get_by_role("button", name="Save").is_visible() and dlg.get_by_role("button", name="Cancel").is_visible())
                inside = o.page.evaluate("document.activeElement.type === 'password' && !!document.activeElement.closest('dialog.ui-password')")
                o.check("focus is in the password box", inside)
                # The box, Cancel and Save: six presses are two full turns. Focus is in the dialog or on the document, never behind it.
                held = []
                for _ in range(6):
                    o.page.keyboard.press("Tab")
                    held.append(o.page.evaluate("document.activeElement === document.body || !!document.activeElement.closest('dialog.ui-password')"))
                o.check("Tab never reaches the page behind the dialog", all(held), str(held))
                h.audit(area, o.page, o.watch, o.label + " with the dialog open", o.phone, errors_before=len(o.watch.console))
                h.shot(o.page, f"password-dialog-{o.theme}-{o.size}")
                o.page.keyboard.press("Escape")
        with other.context(size=(320, 640)) as (ctx, watch):
            page = ctx.new_page()
            page.goto(other.base + "/pipeline")
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, True, 2)
            if ask_for_reference(h, area, page, "320 px", "${MADE_UP_NAME}", "dialog"):
                over = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
                inside = page.evaluate("(() => { const r = document.querySelector('dialog.ui-password').getBoundingClientRect(); return r.left >= 0 && r.right <= window.innerWidth; })()")
                h.check(area, "320 px: the dialog fits and nothing scrolls sideways", over <= 1 and inside, f"{over}px")
                h.shot(page, "password-dialog-320")
        # 1b. The walk at phone size, on a program of its own: cancel, a wrong password, the right one.
        phone = None
        try:
            phone = second_harness(h, "password-phone", DIALOG_CONFIG, files=DIALOG_FILES, listening=False)
            phone_draft = phone.program.folder / "config.draft.yaml"
            with phone.context(size=(375, 700)) as (ctx, watch):
                page = ctx.new_page()
                page.goto(phone.base + "/pipeline")
                page.locator(".ui-steps .ui-step").first.wait_for()
                open_llm_step(page, True, 2)
                if ask_for_reference(h, area, page, "phone", "${MADE_UP_PHONE}", "phone"):
                    password_dialog(page).get_by_role("button", name="Cancel").click()
                    h.check(area, "phone: Cancel closes the dialog, nothing is written, the sentence is under the setting", poll(lambda: password_dialog(page).count() == 0, 5) and not phone_draft.exists() and appears(in_main(page, REFERENCE_SENTENCE), 4000))
                if ask_for_reference(h, area, page, "phone", "${MADE_UP_PHONE2}", "phone again"):
                    password_dialog(page).get_by_label("Password", exact=True).fill(NOT_THE_PASSWORD)
                    page.keyboard.press("Enter")
                    h.check(area, "phone: a wrong password says so in the dialog", appears(password_dialog(page).get_by_text("That is not the password."), 8000))
                    password_dialog(page).get_by_label("Password", exact=True).fill(PASSWORD)
                    password_dialog(page).get_by_role("button", name="Save").click()
                    h.check(area, "phone: the right password saves", poll(lambda: password_dialog(page).count() == 0, 8) and file_has(phone_draft, "MADE_UP_PHONE2"))
        finally:
            if phone:
                phone.program.stop()
        # 2. The walk, in light on a desktop: cancel, a wrong password, the right one, an empty box.
        with other.context("light", "desktop") as (ctx, watch):
            page = ctx.new_page()
            page.goto(other.base + "/pipeline")
            page.locator(".ui-steps .ui-step").first.wait_for()
            page.evaluate("document.addEventListener('focusin', (e) => { if (!e.target.closest('dialog')) window.__last = e.target; })")
            open_llm_step(page, False, 2)
            if ask_for_reference(h, area, page, "desktop", "${MADE_UP_NAME}", "first"):
                dlg = password_dialog(page)
                dlg.get_by_label("Password", exact=True).fill("typed and then cancelled")
                dlg.get_by_role("button", name="Cancel").click()
                h.check(area, "Cancel closes the dialog", poll(lambda: password_dialog(page).count() == 0, 5))
                box = page.get_by_label("Webhook address", exact=True)
                h.check(area, "Cancel leaves the typed text in its box", box.input_value() == "${MADE_UP_NAME}")
                h.check(area, "and the program's sentence is under the setting", appears(in_main(page, REFERENCE_SENTENCE), 4000))
                h.check(area, "focus goes back to the control that had it", page.evaluate("document.activeElement === window.__last"))
                h.check(area, "nothing was written", not draft.exists())
            if ask_for_reference(h, area, page, "desktop", "${MADE_UP_NAME2}", "second"):
                dlg = password_dialog(page)
                # Save with an empty box says so and stays.
                dlg.get_by_role("button", name="Save").click()
                h.check(area, "an empty box does not save and says what to enter", appears(dlg.get_by_text("Enter your password.", exact=True), 3000) and dlg.get_by_label("Password", exact=True).get_attribute("aria-invalid") == "true")
                dlg.get_by_label("Password", exact=True).fill(NOT_THE_PASSWORD)
                page.keyboard.press("Enter")
                again = password_dialog(page).get_by_text("That is not the password.")
                h.check(area, "a wrong password says so in the dialog, which asks again", appears(again, 8000) and password_dialog(page).get_by_label("Password", exact=True).get_attribute("aria-invalid") == "true")
                h.check(area, "and nothing was written", not draft.exists())
                password_dialog(page).get_by_label("Password", exact=True).fill(PASSWORD)
                password_dialog(page).get_by_role("button", name="Save").click()
                h.check(area, "the right password closes the dialog", poll(lambda: password_dialog(page).count() == 0, 8))
                h.check(area, "and the draft holds the reference", file_has(draft, "MADE_UP_NAME2"))
                h.check(area, "the sentence under the setting is gone", poll(lambda: in_main(page, REFERENCE_SENTENCE).count() == 0, 4))
            # 3. A JSON Lines file that exists: asks, saves with the password; the next edit of the draft asks for nothing;
            # a second existing file asks again.
            open_llm_step(page, False, 1)
            file_box = page.get_by_label("File", exact=True)
            file_box.fill("existing.jsonl")
            page.keyboard.press("Tab")
            if need(h, area, "a JSON Lines path that names an existing file opens the dialog", password_dialog(page)):
                dlg = password_dialog(page)
                text = dlg.inner_text()
                h.check(area, "with the program's sentence and the setting in the form's words", EXISTS_SENTENCE in text and "File in step 1" in text, text)
                dlg.get_by_label("Password", exact=True).fill(PASSWORD)
                page.keyboard.press("Enter")
                h.check(area, "with the password the file is saved", file_has(draft, "existing.jsonl") and poll(lambda: password_dialog(page).count() == 0, 8))
            delay = page.get_by_label("Delay", exact=True)
            delay.fill("5m")
            page.keyboard.press("Tab")
            asked = appears(password_dialog(page), 2500)
            h.check(area, "the next unrelated edit of that draft is saved with no dialog", not asked and file_has(draft, "5m"))
            file_box.fill("taken.jsonl")
            page.keyboard.press("Tab")
            if need(h, area, "a second existing file asks again", password_dialog(page)):
                password_dialog(page).get_by_role("button", name="Cancel").click()
                h.check(area, "and cancelled leaves the program's sentence under the file", appears(in_main(page, EXISTS_SENTENCE), 4000) and "taken.jsonl" not in read_settled(draft))
            # 4. A key file of a language model step carries the hint, and setting it asks.
            open_llm_step(page, False, 3)
            key = page.get_by_label("Key file", exact=True)
            said = page.evaluate("""() => {
              const box = [...document.querySelectorAll('.ui-editor input')].find((i) => i.labels && [...i.labels].some((l) => l.textContent.trim() === 'Key file'));
              return box ? (box.getAttribute('aria-describedby') || '').split(' ').map((id) => (document.getElementById(id) || {}).textContent || '').join(' ') : '';
            }""")
            h.check(area, "the key file field carries the hint that changing it asks for the password", "Changing this asks for your password." in said, said)
            key.fill("made-up-key.txt")
            page.keyboard.press("Tab")
            if need(h, area, "setting a key file opens the dialog", password_dialog(page)):
                password_dialog(page).get_by_label("Password", exact=True).fill(PASSWORD)
                page.keyboard.press("Enter")
                h.check(area, "and with the password the key file is in the draft", file_has(draft, "made-up-key.txt"))
            h.check(area, "no console error but the refusals this check provoked", not own_errors(watch.console, PASSWORD_REFUSALS), "; ".join(own_errors(watch.console, PASSWORD_REFUSALS)[:3]))
            h.check(area, "the password is in no address, storage or console line", PASSWORD not in page.url and PASSWORD not in page.evaluate("JSON.stringify([localStorage, sessionStorage])") and not any(PASSWORD in m for m in watch.console))
    finally:
        if other:
            other.program.stop()
    # 5. Settings: turning the database on when its file exists asks, and saves with the password.
    settings = None
    try:
        settings = second_harness(h, "password-settings", EMPTY_CONFIG, files={"messages.db": "made-up, not a database\n"}, listening=False)
        draft = settings.program.folder / "config.draft.yaml"
        with settings.context("light", "desktop") as (ctx, watch):
            page = ctx.new_page()
            page.goto(settings.base + "/settings")
            page.get_by_role("heading", name="Settings", exact=True).wait_for()
            switch = page.get_by_role("switch", name="Save messages")
            switch.click()
            if need(h, "password", "turning the database on when its file exists opens the dialog", password_dialog(page)):
                password_dialog(page).get_by_role("button", name="Cancel").click()
                h.check(area, "Cancel leaves the switch off, shows the sentence under it and writes no draft", poll(lambda: password_dialog(page).count() == 0, 5) and not switch.is_checked() and appears(in_main(page, EXISTS_SENTENCE), 4000) and not draft.exists())
                switch.click()
            if need(h, "password", "turning the database on again opens the dialog", password_dialog(page)):
                text = password_dialog(page).inner_text()
                h.check(area, "with the program's sentence and the setting the program names, in the form's words", EXISTS_SENTENCE in text and "Database file" in text, text)
                password_dialog(page).get_by_label("Password", exact=True).fill(PASSWORD)
                page.keyboard.press("Enter")
                h.check(area, "with the password the database is turned on in the draft", file_has(draft, "Enabled: true"))
            h.shot(page, "password-settings")
    finally:
        if settings:
            settings.program.stop()
    # 6. A value typed before another tab applied a changed config is not written to the step that took its number, and
    # the page says so by itself: "Apply again" is not left on screen for a change that will never be sent.
    check_password_base(h, area)
    check_stale_forms(h, area)


def check_password_base(h, area):
    """A value typed in a tab that is behind: nothing carrying it is sent, and the page says so once, by itself. The path
    behind a press of Apply again before the page has learned of the new config is the write queue's, and is tested there
    (web/test/opqueue.test.mjs): the program refuses that request for its revision."""
    how = "a tab that is behind"
    base = None
    try:
        base = second_harness(h, "password-base", BASE_CONFIG, listening=False)
        draft = base.program.folder / "config.draft.yaml"
        typed = "http://127.0.0.1:9/typed-in-a-tab-that-is-behind"
        with base.context("light", "desktop") as (ctx_a, watch_a), base.context("light", "desktop") as (ctx_b, _):
            page = ctx_a.new_page()
            page.goto(base.base + "/pipeline")
            page.locator(".ui-steps .ui-step").first.wait_for()
            open_llm_step(page, False, 3)
            box = page.get_by_label("Webhook address", exact=True)
            page.get_by_role("button", name="Replace").click()  # the address is a stored secret: its box is behind Replace
            # The program does not get this tab's write: the change waits for "Apply again" under the running config it was made under.
            page.route("**/api/draft/ops", lambda route: route.abort("connectionrefused"))
            box.fill(typed)
            page.keyboard.press("Tab")
            again = page.get_by_role("button", name="Apply again")
            h.check(area, f"{how}: a change the program did not get waits for Apply again", appears(again, 8000))
            page.unroute("**/api/draft/ops")
            sent = []
            page.on("request", lambda r: sent.append(r.post_data or "") if r.method == "POST" and "/api/draft/ops" in r.url else None)
            _, config = base.api(ctx_b, "/api/config")
            running = config["running"]["rev"]
            moved = ctx_b.request.post(base.base + "/api/draft/ops", data={"rev": running, "ops": [{"op": "moveStep", "from": 2, "to": 0}]})
            status = 0
            if moved.status == 200:
                _, config = base.api(ctx_b, "/api/config")
                status = ctx_b.request.post(base.base + "/api/apply", data={"rev": config["draft"]["rev"]}).status
            h.check(area, "the other tab applies a draft that moves the webhook to the front", moved.status == 200 and status in (200, 202), f"{moved.status} {status}")
            changed = poll(lambda: base.api(ctx_b, "/api/config")[1]["running"]["rev"] != running, 20)
            h.check(area, "the running config changed", changed)
            notice = in_main(page, "The running config changed, so this was not saved: Webhook address in step 3.")
            h.check(area, f"{how}: the first tab says the change was not saved, with the setting and the step", appears(notice, 10000))
            page.wait_for_timeout(800)
            h.check(area, f"{how}: the notice is on the page once", notice.count() == 1, str(notice.count()))
            again = page.get_by_role("button", name="Apply again")
            h.check(area, f"{how}: Apply again is not left on screen for a change that will never be sent", not any(b.is_visible() for b in again.all()), f"{again.count()} buttons")
            h.check(area, f"{how}: no request of the first tab carried the typed address", not any(typed in body for body in sent), f"{len(sent)} requests")
            h.check(area, f"{how}: the typed address is in no draft and in no step of the running config", typed not in read_settled(draft) and typed not in read_settled(base.program.folder / "config.yaml"))
    finally:
        if base:
            base.program.stop()


def check_stale_forms(h, area):
    """A setting typed before another tab applied is not sent after it, and a time zone picked after this tab's own Apply
    reaches the draft (the page's idea of the running config follows its own Apply)."""
    base = None
    try:
        base = second_harness(h, "password-stale", BASE_CONFIG, listening=False)
        queue_marker = "48151"
        with base.context("light", "desktop") as (ctx_a, _), base.context("light", "desktop") as (ctx_b, _):
            settings = ctx_a.new_page()
            settings.goto(base.base + "/settings")
            settings.wait_for_selector("#set-access")
            queue = settings.get_by_label("Messages queued")
            sent = []
            settings.on("request", lambda r: sent.append(r.post_data or "") if r.method == "POST" and "/api/draft/ops" in r.url else None)
            # The program does not get the first write: the Settings value waits.
            settings.route("**/api/draft/ops", lambda route: route.abort("connectionrefused"))
            queue.fill(queue_marker)
            queue.blur()
            poll(lambda: settings.get_by_role("button", name="Apply again").count() > 0, 8)
            settings.unroute("**/api/draft/ops")
            sent.clear()
            _, config = base.api(ctx_b, "/api/config")
            running = config["running"]["rev"]
            moved = ctx_b.request.post(base.base + "/api/draft/ops", data={"rev": running, "ops": [{"op": "moveStep", "from": 2, "to": 0}]})
            status = 0
            if moved.status == 200:
                _, config = base.api(ctx_b, "/api/config")
                status = ctx_b.request.post(base.base + "/api/apply", data={"rev": config["draft"]["rev"]}).status
            h.check(area, "stale forms: the other tab applies a draft", moved.status == 200 and status in (200, 202), f"{moved.status} {status}")
            h.check(area, "stale forms: the running config changed", poll(lambda: base.api(ctx_b, "/api/config")[1]["running"]["rev"] != running, 20))
            settings.wait_for_timeout(3000)  # the event reaches the tab
            h.check(area, "stale forms: no request carried the setting typed before the other tab applied", not any(queue_marker in body for body in sent), " | ".join(b[:150] for b in sent))
            # The time zone: picked, applied from this very tab, picked again; the second pick is made under the new running config.
            settings.reload()
            settings.wait_for_selector("#set-time")
            changes = lambda: [c.get("to") for c in (draft_changes(base, ctx_b) or []) if c["path"] == ["ACARSProcessorSettings", "Timezone"]]
            settings.get_by_label("Filter zones").fill("chicago")
            settings.get_by_role("radio", name=re.compile(r"Chicago")).check()
            h.check(area, "zone: the first pick reaches the draft", poll(lambda: changes() == ["America/Chicago"], 10), str(changes()))
            applied = settings.evaluate("""async () => { const m = await import('/assets/js/api.js'); const c = await m.api.config(); return await m.api.apply(c.draft.rev); }""")
            h.check(area, "zone: Apply takes the draft", bool(applied and applied.get("apply")), str(applied))
            h.check(area, "zone: the program runs in the new zone", poll(lambda: base.api(ctx_b, "/api/status")[1].get("timezone") == "America/Chicago", 40))
            # The tab hears of it a moment later. A pick before that is one of the config that ran before, and is not saved.
            zone = settings.locator("#set-time")
            h.check(area, "zone: the tab shows the new zone as the running one", poll(lambda: "Chicago" in zone.locator(".ui-zone-current").inner_text() and zone.get_by_role("button", name="Revert").count() == 0, 20), zone.inner_text()[:200])
            settings.get_by_label("Filter zones").fill("tokyo")
            settings.get_by_role("radio", name=re.compile(r"Tokyo")).check()
            h.check(area, "zone: a second pick in the same tab reaches the draft", poll(lambda: changes() == ["Asia/Tokyo"], 10), str(changes()))
            h.check(area, "zone: the page does not say the running config changed", settings.get_by_text("The running config changed").count() == 0)
    finally:
        if base:
            base.program.stop()


def refusal(status, code):
    """A route handler that answers the session question with a refusal."""
    return lambda route: route.fulfill(status=status, json={"error": code, "message": "made up, from the program"})


def check_refused(h):
    """The program answers the session question with a refusal: the page says why, in words, with one action, and
    does not wait for ever behind a grey skeleton. A real blocked name cannot be used for this: with a password set the
    program refuses the page itself on such a name (a JSON 421), so the interface is never drawn there. The answer is
    put in the page's way instead, in the form the program gives it."""
    area = "refused"
    cases = [
        (421, "host", "This name is not allowed. Open the program by an address it allows (its IP, or 127.0.0.1 on the machine), then add this name under Settings, Login and access."),
        (500, "http_500", "The program answered with an error."),
    ]
    for status, code, sentence in cases:
        with h.context() as (ctx, watch):
            page = ctx.new_page()
            refuse = refusal(status, code)
            page.route("**/api/session", refuse)
            page.goto(h.base + "/pipeline")
            if not need(h, area, f"{status}: the sentence is drawn", in_main(page, sentence).first, 10000):
                continue
            # Every skeleton: the shell has one, and a page that was let in draws its own.
            seen = "[...document.querySelectorAll('.a-wait')].filter((e) => e.getClientRects().length && getComputedStyle(e).visibility !== 'hidden').length"
            gone = poll(lambda: page.evaluate(seen) == 0, 5)
            h.check(area, f"{status}: the loading skeleton is not left on screen", gone, f"{page.evaluate(seen)} of {page.locator('.a-wait').count()} skeletons on screen")
            h.check(area, f"{status}: the page says what is wrong and offers 'Try again', the words of its sentence", page.get_by_role("button", name="Try again", exact=True).is_visible())
            h.check(area, f"{status}: nothing says the program is not answering", "not answering" not in page.locator("#page-state").inner_text())
            h.shot(page, f"refused-{status}")
            # The refusal ends: Try again asks at once, and the page carries on.
            page.unroute("**/api/session", refuse)
            page.get_by_role("button", name="Try again", exact=True).click()
            gone = until(page, "document.querySelectorAll('#page-state .notice').length === 0", 10000)
            h.check(area, f"{status}: Try again asks at once, and the notice goes when the program answers", gone)


OBSERVE_JS = """
() => {
  window.__muts = 0;
  const watch = new MutationObserver((records) => { window.__muts += records.length; });
  for (const el of [document.querySelector('.ui-topbar-status'), document.getElementById('page-state')]) {
    watch.observe(el, { childList: true, subtree: true, characterData: true });
  }
}
"""


# Keeps the last status the program sent, as an event or as an answer: what the page may still show once it is gone.
LAST_STATUS_JS = """(() => {
  const Native = window.EventSource;
  window.EventSource = class extends Native {
    constructor(...a) { super(...a); this.addEventListener("status", (e) => { window.__lastStatus = JSON.parse(e.data); }); }
  };
  const ask = window.fetch;
  window.fetch = async (...a) => {
    const answer = await ask(...a);
    if (answer.ok && String(a[0]).endsWith("/api/status")) window.__lastStatus = await answer.clone().json();
    return answer;
  };
})()"""


def check_offline(h):
    """A stopped program: the page says so within 10 seconds and shows nothing as live. Then the program starts again.
    This is the last check, as it stops the program."""
    area = "offline"
    with h.context() as (ctx, watch):
        page = ctx.new_page()
        page.add_init_script(LAST_STATUS_JS)
        page.goto(h.base + "/pipeline")
        if not need(h, area, "the sources are drawn before the stop", page.locator(".ui-sources-list li").first):
            return
        status = page.locator(".ui-topbar-status")
        marks = page.locator(".ui-sources-state svg")
        h.check(area, "before the stop the page says the program answers", "not answering" not in status.inner_text())
        h.check(area, "before the stop the sources carry state marks and no 'Last known'", marks.count() > 0 and page.locator(".ui-sources-known").count() == 0)
        # A message dropped at intake makes the "Dropped at intake" line. Opened, it stays open while the numbers change.
        h.program.send_udp(made_up_line("made up text, dropped at intake", label="_d"))
        summary = page.locator(".ui-intake > summary")
        shown = appears(summary, 8000)
        h.check(area, "a message dropped at intake shows the 'Dropped at intake' line", shown)
        if shown:
            summary.click()
            h.program.send_udp(made_up_line("a second one, dropped at intake", label="_d", tail=".N00002"))
            counted = until(page, "document.querySelector('.ui-intake > summary').textContent.endsWith(': 2')", 8000)
            h.check(area, "an open 'Dropped at intake' stays open while its numbers change", counted and page.evaluate("document.querySelector('.ui-intake').open"))
        started = time.time()
        h.program.stop()
        took = None
        if appears(status.get_by_text("Program not answering"), 10000):
            took = time.time() - started
        h.check(area, "a stopped program shows 'Program not answering' within 10 seconds" + (f" (took {took:.1f} s)" if took is not None else ""), took is not None and took <= 10, f"{took}")
        if took is not None:
            banner = page.locator("#page-state")
            try_now = page.get_by_role("button", name="Try now")
            h.check(area, "the page also explains it, with a way out", appears(try_now, 2000))
            h.check(area, "the banner says what it shows was known at a time, in the set zone with UTC in brackets",
                    bool(re.search(r"Showing what was known at \d\d:\d\d:\d\d( UTC| \S+ \(.*UTC\))\.", banner.inner_text())), banner.inner_text())
            h.check(area, "the banner says the page tries again by itself", "This page tries again by itself." in banner.inner_text(), banner.inner_text())
            h.check(area, "no source shows a state mark while the program is gone", marks.count() == 0, str(marks.count()))
            # Windows kills the program, so the counts of its last status stay. On Linux it is told to stop, and can say "off" for
            # every source before it goes: only then may the page say so.
            sources = page.locator(".ui-sources-list li").all_inner_texts()
            said = page.evaluate("((window.__lastStatus || {}).sources || []).map((s) => s.state)")
            off = bool(said) and all(s == "off" for s in said)
            h.check(area, "the sources are captioned 'Last known', and their last words stay", page.locator(".ui-sources-known").inner_text() == "Last known"
                    and bool(said) and (all("Off" in s for s in sources) if off else any(" received" in s for s in sources)), f"{sources} after {said}")
            # Redrawn every 2 s by the store's tries, the page must not change what is under a person's hands.
            if shown:
                summary.focus()
            try_now.focus()
            page.evaluate(OBSERVE_JS)
            page.wait_for_timeout(5500)
            h.check(area, "'Try now' keeps keyboard focus through the page's own tries", page.evaluate("document.activeElement.textContent") == "Try now", page.evaluate("document.activeElement.tagName"))
            h.check(area, "nothing in the banner or the status line is rewritten while nothing changes", page.evaluate("window.__muts") == 0, str(page.evaluate("window.__muts")))
            if shown:
                h.check(area, "the open 'Dropped at intake' is still open", page.evaluate("document.querySelector('.ui-intake').open"))
            h.check(area, "the live region is emptied once it has been read", page.locator("#ui-live").inner_text() == "", page.locator("#ui-live").inner_text())
        h.shot(page, "pipeline-offline")
        # The program starts again. Its sessions are kept in memory, so the page is sent to log in, and comes back.
        h.program.start()
        h.program.wait_ready()
        h.check(area, "after a restart the old session is gone and the page goes to the login, keeping where it was", goes_to(page, r"/login\?next=%2Fpipeline", 30000), page.url)
        if "/login" in page.url:
            page.get_by_label("Password", exact=True).fill(PASSWORD)
            page.get_by_role("button", name="Log in").click()
            h.check(area, "after the login the page is back with its marks, and no banner", goes_to(page, r"/pipeline$", 15000)
                    and appears(page.locator(".ui-sources-state svg").first, 15000) and page.locator("#page-state .notice").count() == 0
                    and page.locator(".ui-sources-known").count() == 0 and "not answering" not in page.locator(".ui-topbar-status").inner_text())


# One function per page, in the order they run. A page pull request adds its own line. login runs first: it makes
# the signed-in state the others use. offline runs last: it stops the program.
PAGE_CHECKS = {
    "login": check_login,
    "api": check_api,
    "pipeline": check_pipeline,
    "apply": check_apply,
    "replay": check_replay,
    "messages": check_messages,
    "llm": check_llm,
    "settings": check_settings,
    "password": check_password,
    "refused": check_refused,
    "offline": check_offline,
}


# ---------- Main ----------


def main():
    # A made-up message or a heading with an arrow in it must not stop the report on a console that is not UTF-8.
    for stream in (sys.stdout, sys.stderr):
        if hasattr(stream, "reconfigure"):
            stream.reconfigure(encoding="utf-8", errors="replace")
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--only", action="append", choices=list(PAGE_CHECKS), help="run only this check (login always runs, as the others need its session)")
    parser.add_argument("--binary", help="a program you built; otherwise one is built into a temporary folder")
    parser.add_argument("--out", help="where the screenshots go (outside the repository); default is the temporary folder")
    parser.add_argument("--keep", action="store_true", help="keep the temporary folder with the programs' logs, which is removed when nothing failed")
    parser.add_argument("--headed", action="store_true", help="show the browser")
    args = parser.parse_args()

    # The files the check reads must be in this checkout: a file that git ignores is on one machine only.
    for needed in (CONFIG, ROOT / "schema.json"):
        if not needed.is_file():
            print(f"{needed.relative_to(ROOT).as_posix()} is missing from this checkout: the check cannot run without it. "
                  "If the file is in the repository, check that .gitignore does not hide it (git check-ignore -v <file>).", file=sys.stderr)
            return 2
    from playwright.sync_api import sync_playwright

    if args.out:
        try:
            Path(args.out).resolve().relative_to(ROOT)
            print("--out is inside the repository; screenshots must go outside it", file=sys.stderr)
            return 2
        except ValueError:
            pass
    tmp = Path(tempfile.mkdtemp(prefix="bap-gui-check-"))
    out = Path(args.out) if args.out else tmp / "shots"
    out.mkdir(parents=True, exist_ok=True)
    binary = Path(args.binary) if args.binary else tmp / ("bap.exe" if os.name == "nt" else "bap")
    report = Report()
    program = None
    try:
        if not args.binary:
            build(binary)
        program = Program(binary, tmp / "config", tmp / "program.log")
        state = program.wait_ready()
        report.add("start", "the program starts on a free port and asks for a password", state.get("state") == "setup", str(state))
        wanted = set(args.only or PAGE_CHECKS)
        wanted.add("login")
        if "offline" in wanted:
            wanted.add("api")
        with sync_playwright() as pw:
            # A page can be opened at this made-up name, which nothing outside the browser resolves.
            browser = pw.chromium.launch(headless=not args.headed, args=["--host-resolver-rules=MAP extra.example.test 127.0.0.1"])
            h = Harness(report, program, browser, out, binary, tmp)
            for name, fn in PAGE_CHECKS.items():
                if name in wanted:
                    print(f"\n{name}", flush=True)
                    if name != "login" and h.storage is None:
                        # Without the session login makes, a page would run signed out and report what is not its fault.
                        report.add(name, "not run: login made no session, so the page cannot be checked", False)
                        continue
                    try:
                        fn(h)
                    except Exception as err:  # a check that cannot run is a failed check
                        report.add(name, "the check ran to its end", False, f"{type(err).__name__}: {err}")
            browser.close()
    except Exception as err:
        report.add("start", "the check could set itself up", False, f"{type(err).__name__}: {err}")
    finally:
        if program:
            program.stop()
        programs_ended(report)
    print(report.summary())
    # The temporary folder has the built program, the programs' folders and logs, and without --out the screenshots.
    if args.keep or report.failed:
        print(f"\nscreenshots: {out}\nthe programs' folders and logs: {tmp}")
    else:
        print(f"\nscreenshots: {out}" if args.out else "\n(use --out or --keep to keep the screenshots)")
        shutil.rmtree(tmp, ignore_errors=True)
        if tmp.exists():
            print(f"{tmp} could not be removed: something in it is still open")
    return 1 if report.failed else 0


if __name__ == "__main__":
    sys.exit(main())
