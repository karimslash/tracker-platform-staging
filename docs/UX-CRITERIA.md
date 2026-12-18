# UX acceptance criteria (measurable, per phase gate)

Usability is a requirement with a pass condition, not a later polish pass. A phase does
not close until every row below that applies to it has been demonstrated and written
into the phase report with the evidence (screenshot, test name, or measurement).

| # | Criterion | Pass condition | How it is checked | Phase |
| --- | --- | --- | --- | --- |
| U1 | Keyboard only | Every action on every screen reachable and operable with Tab/Shift-Tab/Enter/Space/Escape, focus visible at all times, no focus trap | Manual pass with the mouse unplugged, recorded as a checklist per screen | 5 |
| U2 | Screen reader | Every input has a label, every icon has a text alternative, every live region announces changes once, page has one h1 and a sane heading order | VoiceOver (iOS) and NVDA (Windows) pass, recorded | 5 |
| U3 | Contrast | Body text ≥ 4.5:1, large text ≥ 3:1, UI borders and focus rings ≥ 3:1 | Measured with a contrast tool, values written in the report | 5 |
| U4 | Status visibility | Every async action shows loading within 200 ms, success or failure within 2 s of the server answering, and the current data age is always visible ("آخر تحديث قبل ٤ ث") | Manual test on a throttled connection | 5 |
| U5 | Empty states | Every list has a designed empty state with the next action, never a blank panel | Screenshot per list | 5 |
| U6 | Error states | Every failure names what happened and what to do next, in Arabic, no error codes alone, and offers a retry | Fault injection: kill the API, drop the DB, deny permission | 5 |
| U7 | Error prevention | Forms validate before submit, invalid input is refused with the reason next to the field, destructive actions (delete device, delete geofence, cut engine) require a typed confirmation and offer undo where the action allows it | Test each destructive action and each required field | 5 |
| U8 | Heuristic review | Nielsen's ten heuristics walked once per phase, findings logged with severity, and every severity ≥3 fixed before the gate | Written review per phase | 1-7 |
| U9 | Three roles | Employee, manager and customer each complete their core task without training: employee adds a device, manager draws a geofence and reads a report, customer finds one vehicle on a phone | Task-based test, 3 people, time to complete recorded | 5 |
| U10 | Arabic first | RTL layout correct for numbers, dates, plates and maps; no mixed-direction text; Arabic-Indic digits where the user expects them | Visual pass on every screen | 5 |

The listener and the simulator have no UI, so phases 0-4 satisfy U8 only; U1-U7 and
U9-U10 bind from phase 5, and the phase 5 gate cannot close without them.
