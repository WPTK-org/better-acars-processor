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
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request
from contextlib import contextmanager
from pathlib import Path
from urllib.parse import quote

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


def free_port(kind=socket.SOCK_STREAM):
    """A port the system hands out now. The program binds it a moment later."""
    with socket.socket(socket.AF_INET, kind) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def go_env():
    env = dict(os.environ)
    # A stray quote in PATH hides go from some tools on this kind of machine.
    env["PATH"] = env.get("PATH", "").replace('"', "")
    return env


def build(binary):
    print(f"building {binary}", flush=True)
    subprocess.run(["go", "build", "-p", "2", "-o", str(binary), "."], cwd=ROOT, env=go_env(), check=True)


class Program:
    """One run of the built program, over its own config folder."""

    def __init__(self, binary, folder, log_path, config_text=None, files=None):
        self.folder = Path(folder)
        self.folder.mkdir(parents=True, exist_ok=True)
        self.port = free_port()
        self.ports = {"5550": free_port(socket.SOCK_DGRAM), "5555": free_port(), "5557": free_port()}
        text = config_text if config_text is not None else CONFIG.read_text(encoding="utf-8")
        for placeholder, port in self.ports.items():
            text = text.replace(f"Port: {placeholder} ", f"Port: {port} ")
        (self.folder / "config.yaml").write_text(text, encoding="utf-8")
        for name, content in (files or {}).items():
            (self.folder / name).write_text(content, encoding="utf-8")
        self.log = open(log_path, "w", encoding="utf-8")
        self.proc = subprocess.Popen(
            [str(binary), "-c", str(self.folder / "config.yaml"), "-listen", f"127.0.0.1:{self.port}"],
            stdout=self.log, stderr=subprocess.STDOUT, cwd=self.folder,
        )
        self.base = f"http://127.0.0.1:{self.port}"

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
        path = self.folder / "setup-code.txt"
        deadline = time.time() + 10
        while time.time() < deadline and not path.exists():
            time.sleep(0.1)
        return path.read_text(encoding="utf-8").strip()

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
        self.log.close()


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
            page.on("console", lambda m: self.console.append(f"{m.type}: {m.text}") if m.type in ("error", "warning") else None)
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
# Colours come back from the browser as rgb() or color(srgb ...), whatever the token's light-dark() or
# color-mix() resolved to. An element behind an image or a gradient is skipped, as is a disabled control.
CONTRAST_JS = r"""
() => {
  const parse = (c) => {
    let m = c.match(/^rgba?\(([^)]+)\)$/);
    if (m) { const p = m[1].split(/[ ,/]+/).filter(Boolean).map(Number); return [p[0], p[1], p[2], p.length > 3 ? p[3] : 1]; }
    m = c.match(/^color\(srgb ([^)]+)\)$/);
    if (m) { const p = m[1].split(/[ /]+/).filter(Boolean).map(Number); return [p[0] * 255, p[1] * 255, p[2] * 255, p.length > 3 ? p[3] : 1]; }
    return null;
  };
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
      if (cs.backgroundImage !== 'none') return null;
      const c = parse(cs.backgroundColor);
      if (c && c[3] > 0) { layers.push(c); if (c[3] >= 1) break; }
    }
    let base = [255, 255, 255, 1];
    for (let i = layers.length - 1; i >= 0; i--) base = over(layers[i], base);
    return base;
  };
  const bad = [];
  let checked = 0;
  for (const el of document.body.querySelectorAll('*')) {
    const own = [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim());
    if (!own || el.closest('[hidden], .visually-hidden') || el.disabled || el.closest(':disabled')) continue;
    const r = el.getBoundingClientRect();
    if (!r.width || !r.height) continue;
    const cs = getComputedStyle(el);
    if (cs.visibility === 'hidden' || cs.display === 'none') continue;
    const bg = background(el);
    const fg0 = parse(cs.color);
    if (!bg || !fg0) continue;
    const fg = over(fg0, bg);
    const l1 = lum(fg), l2 = lum(bg);
    const ratio = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
    const size = parseFloat(cs.fontSize), bold = parseInt(cs.fontWeight, 10) >= 600;
    const need = size >= 24 || (size >= 18.66 && bold) ? 3 : 4.5;
    checked++;
    if (ratio < need) bad.push(el.tagName.toLowerCase() + '.' + el.className + ' "' + el.textContent.trim().slice(0, 30) + '" ' + ratio.toFixed(2) + ' < ' + need);
  }
  return { checked, bad: bad.slice(0, 8) };
}
"""

# Targets: every control that is on screen is at least 24 by 24 px, 44 on a phone. A link inside a sentence is exempt.
TARGETS_JS = r"""
(min) => {
  const small = [];
  for (const el of document.querySelectorAll('a, button, input, select, textarea, summary')) {
    if (el.closest('[hidden], .visually-hidden') || el.classList.contains('ui-skip')) continue;
    const r = el.getBoundingClientRect();
    if (!r.width || !r.height || r.bottom < 0 || r.right < 0) continue;
    const inline = el.tagName === 'A' && getComputedStyle(el).display === 'inline' && el.closest('p, li > span');
    if (inline) continue;
    if (r.width < 24 || r.height < min) small.push(el.tagName.toLowerCase() + '.' + el.className + ' ' + Math.round(r.width) + 'x' + Math.round(r.height));
  }
  return small.slice(0, 8);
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
    return sorted(n for n in names if len(n) >= 6 and re.fullmatch(r"[A-Z][a-z0-9]*[A-Z0-9][A-Za-z0-9]*", n))


# ---------- The harness ----------


class Harness:
    def __init__(self, report, program, browser, out):
        self.report = report
        self.program = program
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
            ctx.close()

    def shot(self, page, name):
        path = self.out / f"{name}.png"
        page.screenshot(path=str(path), full_page=True)
        return path

    # The checks every page gets, in every theme and size.
    def audit(self, area, page, watch, label, phone, errors_before=0, expect_overflow=False):
        # Not "networkidle": the event stream is a request that never ends.
        page.wait_for_load_state("load")
        page.wait_for_timeout(400)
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
        contrast = page.evaluate(CONTRAST_JS)
        self.check(area, f"{label}: contrast ({contrast['checked']} texts)", not contrast["bad"] and contrast["checked"] > 0, "; ".join(contrast["bad"]))
        small = page.evaluate(TARGETS_JS, 44 if phone else 24)
        self.check(area, f"{label}: targets big enough", not small, "; ".join(small))
        text = page.evaluate("document.body.innerText")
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
        page.wait_for_selector("main#main")
        return Opened(self, area, page, watch, label, size == "phone", before, theme, size, name, audit_args)

    def api(self, ctx, path):
        response = ctx.request.get(self.base + path)
        return response.status, (response.json() if "json" in response.headers.get("content-type", "") else response.text())


class Opened:
    """One page open in one theme and size."""

    def __init__(self, h, area, page, watch, label, phone, before, theme, size, name, audit_args):
        self.h, self.area, self.page, self.watch, self.label, self.phone = h, area, page, watch, label, phone
        self.before, self.theme, self.size, self.name, self.audit_args = before, theme, size, name, audit_args

    def audit(self):
        self.h.audit(self.area, self.page, self.watch, self.label, self.phone, self.before, **self.audit_args)
        self.h.shot(self.page, f"{self.name}-{self.theme}-{self.size}")

    def check(self, name, ok, detail=""):
        self.h.check(self.area, f"{self.label}: {name}", ok, detail)


# ---------- Page checks ----------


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
        page.wait_for_url(re.compile(r"/login\?"))
        h.check(area, "a page with no session goes to /login with next", "next=%2Fpipeline%3Fstep%3Ds1" in page.url, page.url)
        page.get_by_role("heading", name="Set a password").wait_for()
        h.check(area, "no password yet: the setup form", page.get_by_label("Setup code").is_visible())
        h.audit(area, page, watch, "setup form", False)
        h.shot(page, "login-setup-form")
        # 2. Mistakes are said in words, next to the field, and nothing is sent for what can be seen at once.
        page.get_by_role("button", name="Set password").click()
        h.check(area, "an empty code is said so", page.get_by_text("Enter the setup code.").is_visible())
        fill_setup(page, code, "short")
        h.check(area, "a short password is refused in words", page.get_by_text("at least 12 characters").is_visible())
        fill_setup(page, code, PASSWORD, repeat=PASSWORD + "x")
        h.check(area, "two different passwords are refused in words", page.get_by_text("The two passwords are not the same.").is_visible())
        fill_setup(page, "AAAA-AAAA-AAAA-AAAA", PASSWORD)
        page.get_by_text("That code is not right").wait_for()
        h.check(area, "a wrong code is refused in words", page.get_by_label("Setup code").get_attribute("aria-invalid") == "true")
        # 3. The right code and a password: the page goes where it was going.
        fill_setup(page, code, PASSWORD)
        page.wait_for_url(re.compile(r"/pipeline\?step=s1$"))
        h.check(area, "setup with the code lands on the page asked for", page.url.endswith("/pipeline?step=s1"), page.url)
        page.get_by_role("heading", name="Pipeline").wait_for()
        h.check(area, "setup-code.txt is deleted after setup", not (program.folder / "setup-code.txt").exists())
        state, _ = h.api(ctx, "/api/status")
        h.check(area, "the new session reads /api/status", state == 200, str(state))
        h.storage = ctx.storage_state()
    # 4. The login page: `next` is followed only inside this site. A new context has no cookie.
    for next_value, want in [
        ("//evil.example", "/pipeline"), ("https://evil.example", "/pipeline"), ("/\\evil.example", "/pipeline"),
        ("javascript:alert(1)", "/pipeline"), ("/messages?q=a", "/messages?q=a"), ("/login", "/pipeline"),
    ]:
        with h.context(signed_in=False) as (ctx, watch):
            page = ctx.new_page()
            page.goto(h.base + "/login?next=" + quote(next_value, safe=""))
            page.get_by_role("heading", name="Log in").wait_for()
            page.get_by_label("Password", exact=True).fill(PASSWORD)
            page.get_by_role("button", name="Log in").click()
            page.wait_for_url(lambda url: not url.removeprefix(h.base).startswith("/login"))
            where = page.url.removeprefix(h.base)
            h.check(area, f"login with next={next_value} goes to {want}", where == want, where)
            h.check(area, f"login with next={next_value} stays on this site", page.url.startswith(h.base))
    # 5. Already logged in: the login page goes straight on.
    with h.context() as (ctx, watch):
        page = ctx.new_page()
        page.goto(h.base + "/login?next=%2Fsettings")
        page.wait_for_url(re.compile(r"/settings$"))
        h.check(area, "a signed-in browser on /login goes to next", page.url.endswith("/settings"), page.url)
    # 6. The login form, in both themes and sizes, then the wait after too many wrong tries.
    for theme in THEMES:
        for size in ("desktop", "phone"):
            with h.context(theme, size, signed_in=False) as (ctx, watch):
                page = ctx.new_page()
                page.goto(h.base + "/login")
                page.get_by_role("heading", name="Log in").wait_for()
                h.audit(area, page, watch, f"login {theme} {size}", size == "phone")
                h.shot(page, f"login-{theme}-{size}")
    with h.context(signed_in=False) as (ctx, watch):
        page = ctx.new_page()
        page.goto(h.base + "/login")
        page.get_by_role("heading", name="Log in").wait_for()
        seen = None
        for _ in range(9):
            page.get_by_label("Password", exact=True).fill("wrong password here")
            page.get_by_role("button", name="Log in").click()
            wait = page.get_by_text(re.compile(r"Too many tries\. Try again in"))
            try:
                wait.wait_for(timeout=2500)
                seen = wait.inner_text()
                break
            except Exception:
                continue
        # Read the state first: the wait is 30 s, and a screenshot on a busy machine can take long.
        disabled = page.get_by_role("button", name="Log in").is_disabled()
        still = page.locator("#summary").inner_text()
        h.shot(page, "login-wait")
        h.check(area, "a wrong password is said in words", seen is not None or page.get_by_text("not right").count() > 0)
        h.check(area, "too many wrong tries show the wait in plain words", bool(seen and re.search(r"in \d+ seconds?\.", seen)), str(seen))
        h.check(area, "during the wait the button is off and the words stay on screen", disabled and "Too many tries" in still, f"{disabled} {still!r}")
    # 7. A login file that cannot be read: setup is blocked, and no form is offered.
    blocked = Program(h.binary, h.tmp / "blocked", h.tmp / "blocked.log", files={"auth.json": "this is not json"})
    try:
        blocked.wait_ready()
        with h.browser.new_context() as ctx:
            page = ctx.new_page()
            page.goto(blocked.base + "/login")
            page.get_by_role("heading", name="Setup is blocked").wait_for()
            h.check(area, "an unreadable login file shows 'Setup is blocked'", True)
            h.check(area, "and offers no form", page.get_by_label("Setup code").count() == 0)
    finally:
        blocked.stop()


def check_pipeline(h):
    """The shell: top bar, navigation, sources line, in both themes and sizes, with the made-up message in."""
    area = "pipeline"
    with h.visit(area, "/pipeline", "pipeline") as opened:
        for o in opened:
            o.page.get_by_role("heading", name="Pipeline").wait_for()
            o.page.wait_for_selector(".ui-sources-list li")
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
            o.check("a source's tag is shown as text", o.page.locator(".ui-sources-name", has_text=XSS_TAG).count() == 1)
            o.check("the draft bar has a place to mount", o.page.locator("#draftbar-docked").count() == 1 and o.page.locator("#draftbar-phone").count() == 1)
            # Keyboard: the skip link is the first stop, and focus is visible.
            o.page.keyboard.press("Tab")
            first = o.page.evaluate("document.activeElement.textContent.trim()")
            outline = o.page.evaluate("getComputedStyle(document.activeElement).outlineStyle")
            o.check("the first Tab stop is 'Skip to content'", first == "Skip to content", first)
            o.check("focus is visible", outline != "none", outline)
    # 320 px, and 200% zoom (which is 640 px wide at the same device size).
    for width in (320, 640):
        with h.context(size=(width, 700)) as (ctx, watch):
            page = ctx.new_page()
            page.goto(h.base + "/pipeline")
            page.wait_for_selector(".ui-sources-list li")
            over = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
            h.check(area, f"at {width} px there is no sideways scrolling", over <= 1, f"{over}px")
    # The same page for every other name the program serves.
    with h.context() as (ctx, watch):
        page = ctx.new_page()
        for path, title in [("/replay", "Replay"), ("/messages", "Messages"), ("/settings", "Settings")]:
            page.goto(h.base + path)
            page.get_by_role("heading", name=title).wait_for()
            h.check(area, f"{path} draws the shell with its title", page.locator(".ui-topbar").count() == 1 and page.title().startswith(title), page.title())
        page.goto(h.base + "/")
        page.wait_for_url(re.compile(r"/pipeline$"))
        h.check(area, "/ goes to /pipeline", True)


def check_replay(h):
    """Nothing but the shell yet: its own page pull request fills this in."""


def check_messages(h):
    """The made-up messages go in here: their text is shown as text, never as markup."""


def check_settings(h):
    """Nothing but the shell yet: its own page pull request fills this in."""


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
            line = json.dumps({
                "timestamp": time.time(), "station_id": "TEST-STATION", "channel": 1, "freq": 131.55, "level": -12.5, "error": 0,
                "mode": "2", "label": "H1", "block_id": "3", "ack": False, "tail": ".N00001", "flight": "XX0001", "msgno": "M01A",
                "text": text, "assstat": "made up", "app": {"name": "made-up-decoder", "ver": "0.0"},
            })
            h.program.send_udp(line)
        deadline = time.time() + 10
        got = 0
        while time.time() < deadline and got < len(XSS_TEXTS):
            _, body = h.api(ctx, "/api/status")
            got = body["counts"]["received"]
            time.sleep(0.2)
        h.check(area, "the made-up messages with markup in their text were received", got >= len(XSS_TEXTS), str(got))


def check_offline(h):
    """A stopped program: the page says so within 10 seconds. This is the last check, as it stops the program."""
    area = "offline"
    with h.context() as (ctx, watch):
        page = ctx.new_page()
        page.goto(h.base + "/pipeline")
        page.wait_for_selector(".ui-sources-list li")
        h.check(area, "before the stop the page says the program answers", "not answering" not in page.locator(".ui-topbar-status").inner_text())
        started = time.time()
        h.program.stop()
        try:
            page.get_by_text("Program not answering").first.wait_for(timeout=10000)
            took = time.time() - started
        except Exception:
            took = None
        h.check(area, "a stopped program shows 'Program not answering' within 10 seconds" + (f" (took {took:.1f} s)" if took is not None else ""), took is not None and took <= 10, f"{took}")
        if took is not None:
            h.check(area, "the page also explains it, with a way out", page.get_by_role("button", name="Try now").is_visible())
        h.shot(page, "pipeline-offline")


# One function per page, in the order they run. A page pull request adds its own line. login runs first: it makes
# the signed-in state the others use. offline runs last: it stops the program.
PAGE_CHECKS = {
    "login": check_login,
    "api": check_api,
    "pipeline": check_pipeline,
    "replay": check_replay,
    "messages": check_messages,
    "settings": check_settings,
    "offline": check_offline,
}


# ---------- Main ----------


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--only", action="append", choices=list(PAGE_CHECKS), help="run only this check (login always runs, as the others need its session)")
    parser.add_argument("--binary", help="a program you built; otherwise one is built into a temporary folder")
    parser.add_argument("--out", help="where screenshots and logs go (outside the repository); default is a temporary folder")
    parser.add_argument("--keep", action="store_true", help="keep the temporary folder")
    parser.add_argument("--headed", action="store_true", help="show the browser")
    args = parser.parse_args()

    from playwright.sync_api import sync_playwright

    tmp = Path(tempfile.mkdtemp(prefix="bap-gui-check-"))
    out = Path(args.out) if args.out else tmp / "shots"
    out.mkdir(parents=True, exist_ok=True)
    try:
        out.resolve().relative_to(ROOT)
        print("--out is inside the repository; screenshots must go outside it", file=sys.stderr)
        return 2
    except ValueError:
        pass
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
            browser = pw.chromium.launch(headless=not args.headed)
            h = Harness(report, program, browser, out)
            h.binary, h.tmp = binary, tmp
            for name, fn in PAGE_CHECKS.items():
                if name in wanted:
                    print(f"\n{name}", flush=True)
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
    print(report.summary())
    print(f"\nscreenshots and the program's log: {out} and {tmp / 'program.log'}")
    if not args.keep and not args.out:
        print("(use --keep or --out to keep them)")
    if not args.keep and not args.out:
        shutil.rmtree(tmp, ignore_errors=True)
    return 1 if report.failed else 0


if __name__ == "__main__":
    sys.exit(main())
