# jev-labels

A CompozyOS extension. After each agent turn, Jev (TypeSafe, through OpenRouter) reads the session and sets two labels on the root session:

- **Type** (single): Build, Fix, Spec, Review, Research, Ops or Content. Jev sets the first Type and changes it when the work of the session changes.
- **Status → On me**: the next step waits on the operator. Jev adds the label when the last reply needs the operator and removes it when it does not.

## How it works

1. The extension declares a `turn.end` hook. CompozyOS runs it as a sync hook.
2. The hook skips non-user sessions. It starts a detached worker and exits at once, so the turn does not wait.
3. The worker skips a session that shares the labels of its root. A fork owns its labels, so the worker classifies it.
4. The worker reads the session with `compozy session events`. It sends two Jev calls in parallel: one Type choice and the On me question bank.
5. The worker writes the label changes with one compare-and-set `compozy session labels update`.

The Host API has no label methods, so the extension uses the `compozy` CLI. The manifest passes the daemon executable as `JEV_LABELS_COMPOZY`.

### Type changes

| Case | Rule |
|---|---|
| No Type yet | Set the best option when its probability is at least `apply_min` (0.6). |
| Same option | Keep. |
| Work changed | Switch when the new option is at least `switch_min` (0.7) and the current one is at most `switch_current_max` (0.2). |
| A person set the Type | Switch only when the new option is at least `override_min` (0.9) and the current one is at most `override_current_max` (0.05). |
| Any switch | The same new option must win `switch_confirm_runs` (2) runs in a row. |

The worker keeps a ledger of the Type it left on each session. When the label differs on the next run, a person changed it, and the strict rule applies.

Jev judges the goal of the whole session, not its current phase. The state includes the session title, because a title such as `Spec: X` names the goal. Publishing, scheduling, releasing or merging the output of the session keeps the label of the goal. Thus a script session stays Content when the posts are scheduled, and a spec session stays Spec when the feature ships.

### On me

The On me bank is the backtested `on-me-v5` bank. Signal = max(blocking question, manual action, review requested). An attention banner counts 0.9. The `offer_only` veto sets the score to 0. The label goes on at 0.6.

## Setup

1. Create the label groups in the profile: `Type` (single) with the seven labels, and `Status` (single) with `On me`.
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
   | `disable_type`, `disable_on_me` | `false` | Turn one classifier off. |

3. Build and install:

   ```sh
   compozy extension build . -o json
   compozy extension install dist/gen-<hash> --scope global --enable
   ```

## Operate

- Decisions: `~/.local/state/compozy-jev-labels/decisions.jsonl` (one line per run).
- Ledger: `~/.local/state/compozy-jev-labels/ledger.json`.
- Tools: `ext__jev_labels__classify` (`id`, `apply`) and `ext__jev_labels__backfill` (`apply`).
- CLI on the built binary:

  ```sh
  ./bin state <session-id>             # the Jev state of a session
  ./bin classify <session-id> [--apply] # one decision; dry run by default
  ./bin backfill [--apply]             # every non-archived label root
  ```

## Evaluation

`eval/` holds the Type backtest scripts. Gold = sessions where two independent raters agree.

| Bank | Split | Gold items | Accuracy | Precision at p ≥ 0.6 | Coverage at p ≥ 0.6 |
|---|---|---|---|---|---|
| type-v1 | dev | 87 | 0.70 | | |
| type-v3 | dev | 87 | 0.82 | 0.86 | 0.83 |
| type-v3 (frozen) | held-out | 109 | 0.77 | 0.86 | 0.79 |
| type-v4 | dev | 87 | 0.79 | | |
| type-v4 | held-out | 109 | 0.78 | | |

The raters agree on 78–80% of the sessions. Most disagreements, for raters and for Jev, are Ops versus Build or Fix.

type-v4 adds the session title and the phase rule. In live use, type-v3 changed three sessions to Ops because of their last phase (post scheduling, a release, a production run). type-v4 classifies all three correctly. type-v4 removes the Build → Ops errors. The raters did not see the titles, so most of the new type-v4 differences are `Spec: X` sessions that Jev calls Spec and the raters call Build.

```sh
python3 -I eval/run_type.py items.json jev.jsonl
python3 -I eval/score_type.py items.json rater-a.jsonl rater-b.jsonl jev.jsonl heldout
```

## Tests

```sh
go test ./...
```
