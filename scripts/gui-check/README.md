# gui-check

A browser check of the web interface.

## check.py

```sh
python scripts/gui-check/check.py                  # build the program, run every check
python scripts/gui-check/check.py --only pipeline  # one check (login always runs: the others use its session)
python scripts/gui-check/check.py --binary PATH    # use a program you built
python scripts/gui-check/check.py --out DIR        # keep the screenshots in DIR
python scripts/gui-check/check.py --keep           # keep the temporary folder, with the programs' logs
```

The files it reads (`testdata/gui/config.yaml`, `schema.json`) must be in the checkout: if one is missing the check stops
at once and names it. (`.gitignore` hides every `config.yaml` except the ones it lists.)

It needs Python with Playwright and its Chromium (`pip install playwright`, `playwright install chromium`) and Go.

What it does:

1. Builds the program into a temporary folder (or takes `--binary`).
2. Starts it with `-c <temporary folder>/config.yaml -listen 127.0.0.1:<free port>`, over a copy of
   [testdata/gui/config.yaml](../../testdata/gui/config.yaml) in which the three ports are swapped for free ones.
3. Signs in through the page, with the code from `setup-code.txt`.
4. Runs one function per page, each in light and dark at 1280 and 390 px, and prints a summary. The exit code is not
   zero when any check fails.

Screenshots go outside the repository; the script refuses an `--out` inside it. The temporary folder, with the config
folder and the log of every program that was started, is removed at the end when no check failed; after a failure it is
kept, and the last line names it.
The program under test gets a proxy that refuses, so it reaches nothing outside this computer.

Checks every page gets (`Harness.audit`):

- no skeleton is left on the page: what it shows has come
- no console error or warning, no content security policy violation, no dialog, nothing loaded from another site
- text with markup in it (the config's source tag, the made-up messages) is shown as text, so no injected element exists
- no sideways scrolling, enough contrast (WCAG 2.x, measured in the page), targets of 24 px (44 px on a phone), in width and in height (the skip link is the one exception: it is off screen until it has focus)
- no option name of the schema in the rendered text, `Ground station` and never `Tower`
- no stand-alone `null`, `undefined`, `NaN` or `[object Object]` in the rendered text (a value that was never set); the
  audit also runs on `/replay`, `/messages` and `/settings`, which have no sources line
- the made-up secret of the config (`MADE-UP-SECRET-TOKEN`) in no page, script, style or answer the page loaded

Checks of the login page: setup with the code, each mistake in words, `next` followed only inside the site
(`//evil.example`, `https://evil.example`, `javascript:` and `/\evil.example` go to `/pipeline` after a login through the
real form; more values are tried through the redirect of a browser that is already signed in), already signed in, the wait after too many tries, the
blocked state. Check of the shell: top bar, navigation, sources words, the place for the draft bar, the total on the
Sources heading row at every width, 320 px and 200% zoom, the keyboard. Last, the program is stopped and the page must
say it is not answering within 10 seconds, show no state mark and the caption "Last known", keep keyboard focus on "Try
now" and an open "Dropped at intake" open while the store tries again, and the program is started again: its sessions
are in memory, so the page goes to the login, and after the login the marks are back.

Check of a refused session question (421, 500): the page says why in words, offers Try again (the words of its
sentence), shows no skeleton, and the notice goes when the program answers. The refusal is put in the page's way with a
route, because with a password set the program refuses a page on a name it does not allow before the interface is drawn.

A check that cannot run is a failed check, never a silent pass: a page whose login made no session is reported as "not
run", a colour the contrast measure cannot read fails it (it reports the element), and a wait that runs out fails the
run. The first wait of a page is a check of its own. Most others end their function: the summary then has one line for
it, and what that function had still to look at was not looked at. The one wait that fails nothing by itself is the one for
a page to stand still (`at_rest`): a page whose text goes on changing is looked at as it is after 5 seconds. A skeleton
that is left on it then fails the audit.

At the end every program the run started must have run until it was stopped, must have stopped within 10 seconds, and
must have no panic in its log, one that it caught and went on after included.

Check of the Messages page (`--only messages`): it starts programs of its own over
[testdata/gui/messages.yaml](../../testdata/gui/messages.yaml), each fed only once its sources are listening, with two
small web servers of its own (an ADS-B list that knows one aircraft, and a webhook that refuses a message whose text
holds FAILME), and feeds them made-up ACARS lines so that the page has one message of every outcome it can show: sent,
filtered with its reason, failed with the reply status of the send, a failed lookup, a message with links, one from a
ground station, and the two markup fixtures. It opens messages (the audit runs again on the open message), walks a trace
with the keyboard, uses the search and each outcome filter, follows `?msg=` (and a message that is not kept, and an id
that is not an id), sends a message while the page is open and waits for the caption's total to count it (the table
shows at most 50 rows, so rows are not counted), and checks that `Tower` is never the word for a ground station, in
light and dark at 1280 and 390 px. A trace row names its step as the Pipeline page's list does, and the open message's
mark says "at step N", a dot and that title. A second program with a database and a webhook address that refuses every
connection holds a message back; the check waits for the program to say `held`, and fails with what it found. A third
has a time zone set: times show in that zone with UTC in brackets, and one from an earlier day has its date. A fourth
has no message at all and shows the empty state.

Check of the Pipeline page's steps (`--only pipeline`): the made-up config's four steps are listed in order by what they
do, each with its counts in words; on a phone the list and the editor take the screen one at a time. A program of its
own with no steps shows the empty state; Add step opens the picker (its filter narrows the list), adding a Webhook step
writes `config.draft.yaml`, a typed address reaches the draft by itself, a misspelt option in the YAML view is answered
with the program's own check lines, and a draft file the program cannot decode shows the draft banner with its lines.
The form is audited in both themes and both sizes, where no option name may appear in the text.

Check of the language model controls in the step form (`--only llm`): a program of its own over [testdata/gui/llm.yaml](../../testdata/gui/llm.yaml),
whose first step is a filter that points at a small web server the check starts on 127.0.0.1. Which part is real and which is
answered by the check:

- Real: Test connection (a round trip from the program to that server; it answers `Connected.`, and with the server stopped the
  program's own failure sentence), the program's limit of one test every 10 seconds (the wait is read from its 429), the draft
  that turns the button off, and `GET /api/llm/signin`, from which the page learns which steps need a sign-in row.
- Answered by the check, through Playwright routes, in the form `internal/app/llm_api_test.go` shows: `POST /api/llm/signin/start`,
  `/finish`, `/api/llm/signout`, `GET /api/llm/signin/models`, and the `signedIn` and `pending` fields of the status. No real
  provider can be reached from a check.

It walks the dialog with the keyboard (focus in, Tab goes round the link, the box, Finish and Close and stays in, Escape closes
and returns focus), each error beside the box, Start again (focus lands on the link in the new body), a ChatGPT sign-in that
returns models as choices for the model field, an editor drawn again by a draft written in another tab while the dialog is open
(the answer is still seen and focus lands on the row's button), a reload, Sign out (also one the service did not confirm), a model
list that could not be read, a pending sign-in that reopens at step 2, one that has run out (a new one is started), and one that
runs out while the dialog is open (Start again beside the line, Finish off). A failed test shows plain words with the program's own
line as muted detail. The ChatGPT notice is a fixed sentence that names the setting by the label the form shows, never its key;
the open ChatGPT dialog gets the same shared checks as the page, option names included. It proves that what is pasted is on no
page, address, storage or console and left the page only in the finish requests. It also checks a Gemini step with no client
(Sign in off, with the words), the refusals 409, 422 and 500 of the test route, a sign-in state that cannot be read (Try again,
one request), a missing style file being caught, and editing being off: Test connection stays on, Sign in and Sign out stay
off after the controls were drawn again (as every second of a test's wait does), and the bar's words are their description.
The form's order is checked (Provider, Service address, Model, Sign in with, API key, Key file, Test connection, Protocol), and
which groups of a language model step are drawn: none for the OpenAI-compatible step, Azure's after Azure was chosen (focus
stays on the control that was changed), and one set through the YAML view stays drawn whatever the provider is. The OpenAI-compatible
step is under 3,000 px tall on a phone, and no control loses its label or its description.

The browser logs every answer of 400 and over to a request as a console error. Only the ones the check provokes on purpose are
left out, by status and route (`PROVOKED` in `check.py`: 409, 422, 429 and 500 of `/api/llm/test`, 404 and 422 of
`/api/llm/signin/finish`); any other, and any 404 under `/assets`, fails.

Covered by the node tests only (`web/test/llmmodel.test.mjs`): the program not answering (button off), the readings of a failed
test's line, a result that must not outlive an apply, two overlapping reads of the sign-in state, and the routes' timeouts. The program's side of the routes is covered by the Go tests only
(`internal/app/llm_api_test.go`), not by this check.

Check of the password dialog (`--only password`): programs of their own, each with the check's made-up password and made-up
files that exist already in its config folder. A reference typed into a stored address opens the dialog in both themes and sizes
(the shared audit runs with the dialog open, focus stays inside it, 320 px does not scroll sideways; screenshots
`password-dialog-<theme>-<size>.png`); Cancel and Escape leave the typed text with the program's sentence under the setting
and give focus back; an empty box does not save; a wrong password is said in the dialog, which asks again; the right one writes
the reference. A JSON Lines path that names an existing file asks, saves with the password, the next unrelated edit of that
draft asks for nothing, and a second existing file asks again. A key file of a language model step carries the hint and asks.
On the Settings page turning the database on when its file exists asks. With two tabs, a value typed in one is not written
to another step after the other tab applied a draft that moved a step: the first tab says it was not saved.

Check of the Settings page (`--only settings`): every group in order (This device, the program settings, Set at start,
Login and access) in both themes and sizes; the owner's texts (owner names, partial messages, CPDLC acknowledgments,
recording); the digest off with one reason while the database is off; the theme acting at once and staying out of the draft;
the keyboard walking every control with focus visible; a read-only config and a program that stops answering. A program of
its own, with a database and a made-up connection string, shows the secret as Set and in no file the page loaded; changing
the time zone adds one draft change, and after Apply every time follows it; removing the name the page is open at is
refused with a sentence, and an address can go; the password and the metrics token. On a phone a closed Sections list at the head of the page
lists the same groups and a link moves focus to a heading that is in view. The change-password form and the login page carry
the same hidden user name. A host list changed in another tab shows after a resync in a box nobody touched, and a box with
unsaved text keeps it and is marked "changed elsewhere", with Load. A 409 readonly answer of the access routes is said in
words under the form.

The editing checks (also `--only pipeline`) use programs of their own, once at 1280 and once at 390 px: the picker opens on
Enter and Space and closes on Escape with focus back on its button; the Enabled switch of a step the file turned off stays
after it was turned on; Revert step puts focus on the editor's heading; Move up keeps focus and says "Moved to step N of M";
Delete step puts focus on a step of the list, then on Add step; after each of these focus is on a control, never on the
page body, under the top bar or under the tab bar; a row typed in keeps its text when a row is added; a reference typed into a box is answered
with a refusal made by a route of the check (the made-up program does not make that answer) and shown in the page's
words; a program stopped while a value is typed gives "Apply again" and keeps the value; a changed address on a step
with a stored secret writes nothing until the secret is entered again, also after another step was shown and this one is
back (the row of the step says "Needs a value" meanwhile); every module is added in turn (and every
condition of the Conditions step) and its form is read for option names, a name and a described-by for each control and
fieldsets for groups. The phone checks include 320 and 640 px with a form open, the phone Back round trip, deleting the
only step, and no animation under `prefers-reduced-motion`.

Check of the draft bar (`--only apply`): on a program of its own with no steps, it adds a step and walks the bar with the
keyboard: Review changes opens a dialog with focus inside (Escape closes it and gives focus back), the check's verdict and
lines come before the list of changes, and Apply draft walks the four named stages to Applied. Restore previous brings the
earlier config back; a config.yaml changed outside the interface is named and loaded with Load the file on disk; Discard
draft asks first. The bar and the dialog are audited in both themes and both sizes. A third program has its config folder
made read-only (a deny entry for the user's SID on Windows, mode 555 elsewhere): the bar says editing is off and why, and
offers no Apply.

The blocks of the apply check run in order and each works on what the one before left (the draft made through the API for
the audits, then Discard, Revert and another tab's Apply). If that draft cannot be made, the blocks that need it are
skipped and the failed check says so, instead of waiting until they time out. The four stages are read from the program's
own `apply` events as the page received them, not from what the bar happened to draw between two frames, so a stage that
passes quickly is still seen. More in this check: with a draft, a changed file offers Load the file on disk and Apply
anyway and never a plain Apply draft, and what Load the file on disk leaves on disk is measured (the file as it was
edited, the draft kept, `config.previous.yaml` untouched); the last control of the page, focused at its foot, is not under
the bar at 1280 and 390 px; the bar and the dialog fit at 320 px and at 200% zoom (640 px wide); the confirmation to
discard lists Keep draft first; after Revert the dialog shows the rest with focus on the next Revert, and after the last
one focus is on the Review changes button or the bar; Tab goes through every stop of the dialog (counted) and wraps to the
first; a page that did not make an Apply draws the new steps with focus still in the list; an invalid value that is held
is dropped by the page's own Restore, which shows the restored steps with no notice; another tab's Apply while a value is
held gives a notice with one action, Load the new config, which goes by itself when the value is cleared; a field keeps
focus when another tab's draft arrives; a mouse button held down on a message, and on a step while the value of the box
that was left is saved, still opens it on release; a value the program did not get is not offered again once a newer one is
saved; after another tab's Apply an address that waits for its secret is dropped and named, and an open message of the run
before names no step of the new list. Files the program may be replacing are read with `read_settled`. Not checked
here: a page with text of its own waiting to be sent when another tab applies, because the 400 ms before the text is sent
makes the moment impossible to hit every time.

Check of the Replay page (`--only replay`): it starts programs of its own over [testdata/gui/replay.yaml](../../testdata/gui/replay.yaml)
and the made-up recording in [testdata/gui/recording](../../testdata/gui/recording) (nine lines: one newly sent by the draft, one no
longer sent, seven the same, one with no distance lookup recorded so that the distance step reads Not checked, one from a ground
station). The Go test `TestGUIRecordingIsWhatTheRecorderWrites` proves that recording byte for byte through the recorder's own
writer, markers included. The check walks the page with the keyboard: Run replay with no draft, then with a made-up draft (totals by
step, the sentence, the change filter with its counts, a row opened with both traces). For progress and Stop it makes the
recording long itself: it replays a probe, takes the program's own seconds for it as the rate, and writes as many lines as hold a
replay open for up to a minute (at least 15 s, or the check says it cannot), so that Stop is never raced by the end. Stop is then
checked in each order of events: the answers as they come, with the event stream cut, with the read after Stop failing, with Stop
refused in the program's own words, and pressed after the replay ended by itself (the page is given the start answer and status of
the moment before the end, and the program answers not running), which shows the finished result and says nothing was stopped.
The rest: a draft edit marking the result out of date; failed requests leaving the focus on the control that failed, with its
reason tied to it; one time on the source line when the lines share a moment; recording off with Turn on recording (and its
refusals in words); recording off with the lines kept (a program over a config with recording off and a recording folder, so its
own status says so); recording on but empty; and the program stopping, when Run replay goes off and no state mark is drawn. The
states are audited in light and dark at 1280 and 390 px.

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
