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
    // A row button of a card list stretches over its whole card (::after), so the card is the target.
    const covers = el.classList.contains('ui-rowbtn') && getComputedStyle(el, '::after').content !== 'none' && el.closest('tr');
    // A switch or a box inside its label: the label is the target, as a click on its words works too.
    const label = (el.type === 'checkbox' || el.type === 'radio') && el.closest('label');
    const r = (covers || label || el).getBoundingClientRect();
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
    # "OpenAI" is a setting's name and also the company's name, which a sentence may use.
    names.discard("OpenAI")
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

    def audit(self, suffix=""):
        self.h.audit(self.area, self.page, self.watch, self.label + suffix, self.phone, self.before, **self.audit_args)
        self.h.shot(self.page, f"{self.name}{suffix}-{self.theme}-{self.size}")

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
            o.check("a source's tag is shown as text", o.page.locator(".ui-sources-name", has_text=XSS_TAG).count() == 1)
            o.check("the draft bar has a place to mount", o.page.locator("#draftbar-docked").count() == 1 and o.page.locator("#draftbar-phone").count() == 1)
            titles = o.page.locator(".ui-step-title").all_inner_texts()
            o.check("the steps are listed in order, each by what it does", titles == ["Has text", "JSON Lines file", "Text at least 100000 characters", "Webhook"], str(titles))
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
            page.wait_for_selector(".ui-sources-list li")
            page.wait_for_selector(".ui-steps .ui-step")
            over = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
            h.check(area, f"at {width} px there is no sideways scrolling", over <= 1, f"{over}px")
            page.locator(".ui-step-btn", has_text="Webhook").click()
            page.locator(".ui-editor h2").wait_for()
            over = page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
            h.check(area, f"at {width} px the editor has no sideways scrolling", over <= 1, f"{over}px")
    # The same page for every other name the program serves.
    with h.context() as (ctx, watch):
        page = ctx.new_page()
        for path, title in [("/replay", "Replay"), ("/messages", "Messages"), ("/settings", "Settings")]:
            page.goto(h.base + path)
            page.get_by_role("heading", name=title, exact=True).wait_for()
            h.check(area, f"{path} draws the shell with its title", page.locator(".ui-topbar").count() == 1 and page.title().startswith(title), page.title())
        page.goto(h.base + "/")
        page.wait_for_url(re.compile(r"/pipeline$"))
        h.check(area, "/ goes to /pipeline", True)
    check_pipeline_steps(h)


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
            text = draft.read_text(encoding="utf-8") if draft.exists() else ""
            h.check(area, "adding a Webhook step writes config.draft.yaml", draft.exists() and "Webhook" in text and "Send" in text, text)
            h.check(area, "the list shows the new step as New, with no counts", page.locator(".ui-step .ui-changed", has_text="New").count() == 1 and page.locator(".ui-step-counts").count() == 0)
            page.get_by_label("Webhook address", exact=True).fill(address)
            page.wait_for_timeout(1000)
            h.check(area, "a typed address reaches the draft file by itself", address in draft.read_text(encoding="utf-8"))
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
            page.wait_for_timeout(600)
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


def check_replay(h):
    """Nothing but the shell yet: its own page pull request fills this in."""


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


def second_harness(h, name, config_text, files=None):
    """Another program on its own config folder, set up and signed in, with a harness of its own."""
    program = Program(h.binary, h.tmp / name, h.tmp / f"{name}.log", config_text=config_text, files=files)
    try:
        program.wait_ready()
        ctx = h.browser.new_context()
        try:
            answer = ctx.request.post(program.base + "/api/setup", data={"code": program.setup_code(), "password": PASSWORD})
            if answer.status not in (200, 204):
                raise RuntimeError(f"setup of {name} answered {answer.status}")
            other = Harness(h.report, program, h.browser, h.out)
            other.binary, other.tmp = h.binary, h.tmp
            other.storage = ctx.storage_state()
        finally:
            ctx.close()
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


def check_messages(h):
    """Every outcome the page can show, fed through a program of its own with made-up messages: sent, filtered with its
    reason, a failed send with the reply status, a failed lookup, a message with links, one from a ground station and
    the markup fixtures. Then: open one, walk its trace with the keyboard, the search, each outcome filter, in light
    and dark at 1280 and 390 px. A second program with a database, whose webhook is not there, holds a message back."""
    area = "messages"
    services = FakeServices()
    main = other = zoned = empty_h = None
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
                o.page.locator(".m-table tbody tr").nth(0).wait_for()
                rows_before = o.page.locator(".m-table tbody tr").count()
                send(acars_line(f".N0004{live}", f"XX004{live}", "MADE UP LIVE MESSAGE"))
                live += 1
                o.check("a message sent while the page is open appears without a reload", poll(lambda: o.page.locator(".m-table tbody tr").count() > rows_before), str(rows_before))
                o.check("Ground station is never worded Tower on this page", "Tower" not in o.page.inner_text("body"))
        # A message nothing has kept yet, and no message at all, are states of their own.
        with main.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(main.base + "/messages?msg=not-an-id")
            page.locator(".m-table").wait_for()
            h.check(area, "an id that is not an id is refused in words", page.get_by_text("not a message id").count() == 1)

        # The second program has a database, so a message that cannot be sent is held for the next start.
        other = second_harness(h, "messages-b", services.config(database=str(h.tmp / "messages-b" / "messages.db").replace("\\", "/"), hook=free_port()))
        other.program.send_udp(acars_line(".N00021", "XX0021", "MADE UP HELD REPORT"))
        records = wait_for_messages(other, 1, timeout=90, state="held")
        h.check(area, "with a database a refused send is held", bool(records) and records[0]["outcome"]["state"] == "held", str([r["outcome"] for r in records]))
        with other.visit(area, "/messages", "messages-held") as opened:
            for o in opened:
                o.page.locator(".m-table tbody tr").first.wait_for()
                o.audit()
                o.check("the list says Held in words", "Held" in o.page.locator(".m-results").inner_text())
                open_row(o, "N00021")
                o.audit("-open")
                o.check("its trace shows the send row as held with its try", o.page.locator('.m-panel li[data-result="held"]').count() == 1 and o.page.locator(".m-panel .ui-tries tbody tr").count() >= 1 and o.page.locator(".m-panel .ui-tries .ui-fail").count() >= 1)
        # A program with a time zone set: a time is in that zone with UTC in brackets, and one from an earlier day has its date.
        zoned = second_harness(h, "messages-z", services.config(timezone="America/New_York"))
        zoned.program.send_udp(acars_line(".N00031", "XX0031", "MADE UP ZONE REPORT"))
        zoned.program.send_udp(acars_line(".N00032", "XX0032", "MADE UP OLDER REPORT", ago=30 * 3600))
        wait_for_messages(zoned, 2)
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
        # No message at all: the empty state, with its cause and one action.
        empty_h = second_harness(h, "messages-c", services.config())
        with empty_h.visit(area, "/messages", "messages-empty", themes=["light"], sizes=("desktop",)) as opened:
            for o in opened:
                o.page.get_by_role("heading", name="No messages yet").wait_for()
                o.audit()
                o.check("no messages: the cause and one action", "Nothing has reached step 1" in o.page.locator(".empty").inner_text() and o.page.locator(".empty button").count() == 1)
        empty_h.program.stop()
    finally:
        for hh in (main, other, zoned, empty_h):
            if hh:
                hh.program.stop()
        services.stop()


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


def tab_stops(page, limit=160):
    """Presses Tab through the page and lists what takes focus, as (control, visible focus). Stops when focus leaves."""
    js = """() => {
      const el = document.activeElement;
      if (!el || el === document.body) return null;
      const box = el.closest('label') || el;
      const looks = (e) => { const s = getComputedStyle(e); return s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) > 0; };
      const name = (el.getAttribute('aria-label') || (el.labels && el.labels[0] && el.labels[0].textContent) || el.textContent || el.id || el.tagName).trim().slice(0, 40);
      return { tag: el.tagName.toLowerCase(), name, visible: looks(el) || looks(box), inMain: !!el.closest('main, header, nav'), off: !!el.closest(':disabled') };
    }"""
    stops = []
    for _ in range(limit):
        page.keyboard.press("Tab")
        info = page.evaluate(js)
        if info is None:
            break
        stops.append(info)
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
            o.check("a setting is never shown as Unset", not re.search(r"\bUnset\b", text))
            o.check("hiding owner names is an on or off switch with the schema's explanation", o.page.get_by_role("switch", name="Hide owner names from public receivers").count() == 1 and "Hide the names of aircraft owners and operators from receivers marked Public" in text)
            o.check("keeping partial messages carries a warning that names filters", "Partial messages can change what filters decide" in text)
            o.check("keeping CPDLC acknowledgments explains on and off and recommends off", "Off is recommended" in text and "Turn it on to see which ground instruction" in text)
            o.check("recording says it holds the message text as received, and has its size in megabytes", "nothing taken out" in text and o.page.get_by_label("Recording size (MB)").count() == 1)
            digest = o.page.locator("#set-digest")
            o.check("with the database off the digest is off, with one reason", digest.locator(".ui-set-why").is_visible() and "database" in digest.locator(".ui-set-why").inner_text() and o.page.get_by_label("How often").is_disabled() and digest.locator(".ui-set-why:visible").count() == 1, digest.inner_text()[:200])
            o.check("the sources say what each is doing now", "Listening" in o.page.locator("#set-sources").inner_text() and "Not connected" in o.page.locator("#set-sources").inner_text())
            o.check("every setting shows its default where the value differs, and Reset with it", o.page.locator("#set-sources").get_by_text("Default: ").count() >= 1)
            start = o.page.locator("#set-start").inner_text()
            o.check("Set at start shows the web address and how it was set, in words", "Web address" in start and "127.0.0.1" in start and "The program's own choice" in start or "Set by a flag" in start, start[:200])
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
        page.get_by_role("radio", name=re.compile(r"^System")).check()
        h.check(area, "System follows the device again", page.evaluate("localStorage.getItem('bap-theme')") is None)
        # The keyboard walks every control of the page, in order, with focus always visible.
        page.reload()
        page.wait_for_selector("#set-access")
        stops = tab_stops(page)
        names = [s["name"] for s in stops]
        h.check(area, "the keyboard reaches the first and the last group", any("System" in n for n in names) and any("Make token" in n for n in names), str(names[:6]) + " ... " + str(names[-4:]))
        h.check(area, "every stop of the keyboard has a visible focus", all(s["visible"] for s in stops if not s["off"]), str([s["name"] for s in stops if not s["visible"] and not s["off"]][:5]))
        # A phone-sized read-only page and a page whose program stops answering.
        def read_only(route):
            real = route.fetch()
            route.fulfill(response=real, json={**real.json(), "readOnly": {"reason": "the config folder cannot be written"}})

        page.route("**/api/status", read_only)
        page.reload()
        page.wait_for_selector("#set-access")
        h.check(area, "a config that cannot be changed says why and turns the fields off", "the config folder cannot be written" in page.locator(".s-state").inner_text() and page.get_by_label("Messages queued").is_disabled())
        h.shot(page, "settings-readonly")
        page.unroute("**/api/status")
    # A program of its own: a secret setting, the time zone through Apply, the refusal to remove this host, the password.
    other = second_harness(h, "settings-db", SETTINGS_CONFIG)
    try:
        with other.visit(area, "/settings", "settings-db", themes=["light", "dark"], sizes=("desktop", "phone")) as opened:
            for o in opened:
                o.page.wait_for_selector("#set-access")
                o.audit()
                db = o.page.locator("#set-database")
                o.check("a secret setting shows Set and no box with its value", "Set" in db.inner_text() and db.locator('input[type="password"]:visible').count() == 0 and DB_MARKER not in o.page.content())
                o.check("with the database on the digest is on and shows its receiver", o.page.get_by_label("How often").is_enabled() and o.page.locator("#set-digest").get_by_text("Webhook").count() >= 1)
        leaked = [u for w in other.watches for u, body in w.bodies if DB_MARKER in body]
        h.check(area, "no answer or file the page loaded holds the secret setting's value", not leaked, ", ".join(leaked[:3]))
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(other.base + "/settings")
            page.wait_for_selector("#set-time")
            before = page.locator(".ui-zone-now").inner_text()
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
            h.check(area, "until Apply every time still follows the running zone", page.locator(".ui-zone-now").inner_text() == before or "UTC" in page.locator(".ui-zone-now").inner_text(), before)
            applied = page.evaluate("""async () => { const m = await import('/assets/js/api.js'); const c = await m.api.config(); return await m.api.apply(c.draft.rev); }""")
            h.check(area, "Apply takes the draft", bool(applied and applied.get("apply")), str(applied))
            ok = poll(lambda: other.api(ctx, "/api/status")[1].get("timezone") == "America/Chicago", 40)
            h.check(area, "after Apply the program runs in the new zone", ok)
            page.wait_for_function("document.querySelector('.ui-zone-now') && /CST/.test(document.querySelector('.ui-zone-now').textContent)", timeout=15000)
            now = page.locator(".ui-zone-now").inner_text()
            h.check(area, "after Apply every time on the page follows it, with UTC in brackets", "CST" in now and re.search(r"\([^)]*\d\d:\d\d:\d\d UTC\)", now) is not None, now)
            h.check(area, "after Apply the page has no draft left and the zone is the running one", draft_changes(other, ctx) == [] and "Current:" in page.locator("#set-time").inner_text())
        with other.context() as (ctx, watch):
            page = ctx.new_page()
            page.goto(other.base + "/settings")
            page.wait_for_selector("#set-access")
            # Login and access.
            area_box = page.get_by_label("Allowed host names")
            h.check(area, "the allowed host names list holds the name the page was set up on", other.base.split("//")[1].split(":")[0] in area_box.input_value(), area_box.input_value())
            area_box.fill("")
            page.get_by_role("button", name="Save names").click()
            err = page.locator("#set-access .field-error")
            err.first.wait_for()
            h.check(area, "removing the host the page is open on is refused with a sentence", "This page is open at " + other.base.split("//")[1].split(":")[0] in err.first.inner_text(), err.first.inner_text())
            status, view = other.api(ctx, "/api/access")
            h.check(area, "the refused change is not saved", other.base.split("//")[1].split(":")[0] in view["allowedHosts"], str(view))
            page.get_by_role("button", name="Make token").click()
            page.get_by_label("New metrics token").wait_for()
            h.check(area, "a new metrics token is shown once, and the state says Set", len(page.get_by_label("New metrics token").input_value()) > 16 and "Set" in page.locator("#set-access .ui-secret-state").inner_text())
            h.shot(page, "settings-access")
            page.get_by_label("Current password").fill("not the password at all")
            page.get_by_label("New password", exact=True).fill("a different made up password 7")
            page.get_by_label("Repeat new password").fill("a different made up password 7")
            page.get_by_role("button", name="Change password").click()
            page.get_by_text("The current password is not right.").wait_for()
            h.check(area, "a wrong current password is said in words", True)
            page.get_by_label("Current password").fill(PASSWORD)
            page.get_by_label("Repeat new password").fill("something else entirely 99")
            page.get_by_role("button", name="Change password").click()
            h.check(area, "two different new passwords are said in words", page.get_by_text("The two new passwords are not the same.").count() == 1)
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
            page.wait_for_function("document.querySelector('.s-fields').disabled", timeout=5000)
            h.check(area, "when the program stops answering the fields are off and what was typed is kept", box.is_disabled() and box.input_value() == "1234" and "not answering" in page.locator(".s-state").inner_text())
            h.shot(page, "settings-offline")
    finally:
        other.program.stop()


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
