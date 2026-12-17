# jev-labels

A CompozyOS extension. Jev (TypeSafe, through OpenRouter) reads each root session after an agent turn and sets labels in five groups:

| Group | Mode | Labels | Question |
|---|---|---|---|
| Type | single | Spec, Design, Feature, Fix, Polish, Ship, Setup, Review, Research, Strategy, Content, Marketing, Admin | What kind of work is the goal of the session? |
| Business | single | Proto, Courses, Audience, Reload, Compozy, Worqio, AdvOS, Clients, Workbench, Personal | Which business is the work for? |
| Money | single | Direct, Indirect, None | Does the work bring money now, later, or not at all? |
| Status | single | Approve, Decide, Feedback, Manual, Provide, Test, Retry, Done, Idle | What does the last reply wait for first from the operator? When nothing waits, is the work done? |
| Flags | multiple | Agent-run, Focus | Does an agent drive the session? Does the ask need more than 5 minutes of thought? |

The bank in `bank.json` holds the questions, the label names and the thresholds. The business list fits one operator. Change it for another operator. Keep client names and revenue facts in a private bank and set `bank_file` (see Setup). The worker checks the bank when it loads it and stops on a label with no question option.

## How it works

1. The extension declares two hooks: `turn.start` and `turn.end`. CompozyOS runs them as sync hooks.
2. The hook skips non-user sessions. It starts a detached worker and exits at once, so the turn does not wait.
3. The worker skips a session that shares the labels of its root. Child, subagent and swarm sessions get no labels and cost no Jev calls.
4. On `turn.start`, the worker removes the Status labels and Focus, because the operator answered the agent.
5. On `turn.end`, the worker reads the session with `compozy session events`. It sends two Jev calls in parallel:
   - The work call reads the title, the workspace and the requests. It answers Type, Business, Money and Agent-run.
   - The reply call reads the last reply of the agent. It answers Status and Focus.
6. The worker writes all label changes with one compare-and-set `compozy session labels update`.

The Host API has no label methods, so the extension uses the `compozy` CLI. The manifest passes the daemon executable as `JEV_LABELS_COMPOZY`. Set `JEV_LABELS_PROFILE` to run the CLI in a profile other than the profile of the hook payload.

### Single groups

Type, Business and Money use the same rules:

| Case | Rule |
|---|---|
| No label yet | Set the best option when its probability is at least `apply_min` (0, so every session gets a label). |
| Same option | Keep. |
| Work changed | Switch when the new option is at least `switch_min` (0.7) and the current one is at most `switch_current_max` (0.2). |
| A person set the label | Switch only when the new option is at least `override_min` (0.9) and the current one is at most `override_current_max` (0.05). |
| Any switch | The same new option must win `switch_confirm_runs` (2) runs in a row. |

The worker keeps a ledger of the labels it left on each session. When a label differs on the next run, a person changed it, and the strict rule applies. When the worker sets an option, it removes every other label of the group, also an archived one.

Jev judges the goal of the whole session, not its current phase. Publishing, releasing or merging the output of the session keeps the label of the goal. A title prefix sets the Type in code, with no Jev answer: `Spec:` gives Spec, `Fix:` gives Fix, `Design:` gives Design and `Research:` gives Research.

### Status

1. The choice question `kind` picks the main thing that the reply waits for. The option `none` means that nothing blocks the work.
2. When `kind` gives `none`, the choice question `rest` (set by `rest_question` and `rest`) picks Done or Idle:
   - Done: the main work is complete. Optional offers for more work do not change this.
   - Idle: the main work is still open, but nothing waits on the operator. For example, the agent waits for CI or another session, or the work stopped halfway.
3. The group is single, so the Compozy UI can group sessions by it. `secondary_threshold` is 0, so no second kind is added. A value above 0 adds a kind whose noul answer reaches it, but only in a multiple group.
4. Focus goes on when a kind is set and the `focus` answer is at least 0.8. Done and Idle never get Focus.

A session that is in a turn has no Status label. The worker sets it when the turn ends.

### Flags

The worker decides Agent-run once per session, at threshold 0.8. Later runs do not change it, so the operator can remove it.

## Setup

1. Create the label groups in the profile with the names and modes in the table above.
2. Write `~/.config/compozy-jev-labels/config.json`:

   ```json
   {"mode": "active", "env_file": "/path/to/.env"}
   ```

   The worker reads `OPENROUTER_API_KEY` from the environment, else from `env_file`. Hook processes get a minimal environment, so set `env_file`.

   | Field | Default | Meaning |
   |---|---|---|
   | `mode` | `active` | `active` writes labels. `shadow` only logs. `off` does nothing. |
   | `env_file` | none | Dotenv file with `OPENROUTER_API_KEY`. |
   | `model` | `typesafe/jev-1.14` | Jev model slug on OpenRouter. |
   | `bank_file` | embedded `bank.json` | Private bank with the same format. It replaces the embedded bank. |
   | `disable_type` | `false` | Turn the work call off. |
   | `disable_on_me` | `false` | Turn the reply call off. |

3. Build and install:

   ```sh
   compozy extension build . -o json
   compozy extension install dist/gen-<hash> --scope global --enable
   ```

## Operate

- Decisions: `~/.local/state/compozy-jev-labels/decisions.jsonl` (one line per run).
- Ledger: `~/.local/state/compozy-jev-labels/ledger.json`. The worker reads a v0.1 ledger and moves its Type record to the v2 format. Build becomes Feature. Ops is retired.
- Tools: `ext__jev_labels__classify` (`id`, `apply`) and `ext__jev_labels__backfill` (`apply`).
- CLI on the built binary:

  ```sh
  ./bin state <session-id>             # the Jev state of a session
  ./bin classify <session-id> [--apply] # one decision. Dry run by default.
  ./bin backfill [--apply]             # every non-archived label root
  ```

## Evaluation

The gold set has 330 real sessions from two machines. Two independent raters labeled each session with the same written rules. The score counts only the sessions where the two raters agree. A hash of the session ID splits the sessions into dev (153) and held-out (177). The bank was tuned on dev only, then frozen. The held-out split ran once. The scores are for the private bank of the operator. The embedded bank has the same questions without the client names and the revenue facts.

| Field | Raters agree (held-out) | Dev | Held-out |
|---|---|---|---|
| Business | 95% | 0.92 | 0.91 |
| Money | 94% | 0.91 | 0.87 |
| Type | 86% | 0.84 | 0.80 |
| Status kind, exact set | 78% | 0.87 | 0.85 |
| Status Done or Idle | 95% | 0.93 | 0.91 |

Held-out detail:

- Status, any kind: precision 0.86, recall 0.91. The first draft bank had recall 0.78 and an exact set of 0.78.
- Agent-run: precision 1.00, recall 0.55.
- Focus: precision 0.75, recall 1.00.
- Done or Idle: a second gold set of 175 sessions where both raters found no kind (dev 75, held-out 100). Idle precision 0.88, recall 0.78. Done precision 0.92, recall 0.96.
- Test and Feedback have few gold examples (3 to 5 each). Their scores are not stable.

One run costs about US$0.00025 (two Jev calls).

```sh
python3 -I eval/run_v2.py items.json bank.json jev.jsonl
GOLD_DIR=gold BANK=bank.json NEEDS_MODE=choice NEEDS_SEC=0.95 AR_T=0.8 FOCUS_T=0.8 \
  python3 -I eval/score_v2.py jev.jsonl heldout
```

`eval/run_rest.py` and `eval/score_rest.py` run and score the `rest` question alone. `eval/run_type.py` and `eval/score_type.py` score the v0.1 Type bank format.

## Tests

```sh
go test ./...
```
