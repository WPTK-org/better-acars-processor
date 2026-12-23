# gui-check

A browser check of the web interface, and a check of the files copied from the design.

## check.py

```sh
python scripts/gui-check/check.py                  # build the program, run every check
python scripts/gui-check/check.py --only pipeline  # one check (login always runs: the others use its session)
python scripts/gui-check/check.py --binary PATH    # use a program you built
python scripts/gui-check/check.py --out DIR        # keep screenshots and the program's log in DIR
```

It needs Python with Playwright and its Chromium (`pip install playwright`, `playwright install chromium`) and Go.

What it does:

1. Builds the program into a temporary folder (or takes `--binary`).
2. Starts it with `-c <temporary folder>/config.yaml -listen 127.0.0.1:<free port>`, over a copy of
   [testdata/gui/config.yaml](../../testdata/gui/config.yaml) in which the three ports are swapped for free ones.
3. Signs in through the page, with the code from `setup-code.txt`.
4. Runs one function per page, each in light and dark at 1280 and 390 px, and prints a summary. The exit code is not
   zero when any check fails.

Screenshots and the program's log go outside the repository; the script refuses an `--out` inside it.

Checks every page gets (`Harness.audit`):

- no console error or warning, no content security policy violation, no dialog, nothing loaded from another site
- text with markup in it (the config's source tag, the made-up messages) is shown as text, so no injected element exists
- no sideways scrolling, enough contrast (WCAG 2.x, measured in the page), targets of 24 px (44 px on a phone)
- no option name of the schema in the rendered text, `Ground station` and never `Tower`
- the made-up secret of the config (`MADE-UP-SECRET-TOKEN`) in no page, script, style or answer the page loaded

Checks of the login page: setup with the code, each mistake in words, `next` followed only inside the site
(`//evil.example` and `https://evil.example` go to `/pipeline`), already signed in, the wait after too many tries, the
blocked state. Check of the shell: top bar, navigation, sources words, the place for the draft bar, 320 px and 200% zoom,
the keyboard. Last, the program is stopped and the page must say it is not answering within 10 seconds.

Check of the Messages page (`--only messages`): it starts programs of its own over [testdata/gui/messages.yaml](../../testdata/gui/messages.yaml),
with two small web servers of its own (an ADS-B list that knows one aircraft, and a webhook that refuses a message
whose text holds FAILME), and feeds them made-up ACARS lines so that the page has one message of every outcome it can show:
sent, filtered with its reason, failed with the reply status of the send, a failed lookup, a message with links, one from a
ground station, and the two markup fixtures. A second program with a database and no webhook holds a message back; a
third has no message at all. It opens messages, walks a trace with the keyboard, uses the search and each outcome
filter, follows `?msg=` (and a message that is not kept), and audits light and dark at 1280 and 390 px.

Check of the Replay page (`--only replay`): it starts programs of its own over [testdata/gui/replay.yaml](../../testdata/gui/replay.yaml)
and the made-up recording in [testdata/gui/recording](../../testdata/gui/recording) (nine lines: one newly sent by the draft, one no
longer sent, seven the same, one with no distance lookup recorded so that the distance step reads Not checked, one from a ground
station). It walks the page with the keyboard: Run replay with no draft, then with a made-up draft (totals by step, the sentence,
the change filter with its counts, a row opened with both traces); a longer run with its progress, Stop keeping the previous result;
a draft edit marking the result out of date; recording off with Turn on recording (and its refusals in words), recording on but
empty; and the program stopping, when Run replay goes off and no state mark is drawn. The states are audited in light and dark at
1280 and 390 px.

### Adding a page

Write `check_<page>(h)` in check.py, add it to `PAGE_CHECKS`, and describe it here. Inside it:

```python
with h.visit("settings", "/settings", "settings") as opened:   # every theme and size
    for o in opened:
        o.page.get_by_role("heading", name="Settings").wait_for()
        o.audit()                                              # the shared checks above, and a screenshot
        o.check("its own claim", condition, "detail on failure")
```

Test data stays made up: change `testdata/gui`, never use a real message.

## diffcopy.py

```sh
python scripts/gui-check/diffcopy.py --mockups PATH_TO_MOCKUPS
```

Checks that `tokens.css`, `components.css`, `theme.js`, `fonts.css`, the OFL texts, the four fonts and `icons.svg` equal
the approved mockups, apart from the lines listed in the script. The mockups are not in the repository.
