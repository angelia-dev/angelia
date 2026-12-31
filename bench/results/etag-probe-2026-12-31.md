# ETag probe on 100 repositories, 2026-12-31

Step 1 of [ADR 0046](../../docs/adr/0046-github-release-change-detection.md), run as described in the
[evidence file](etag-evidence-2026-12-20.md#the-probe-to-run-on-the-benchmark-machine): 100 repositories, 25
per bucket, four endpoints each. Round 2 repeats round 1's requests one hour later with its ETags.

- Round 1: 08:56:33 to 08:57:04 UTC. Round 2: 09:56:40 to 09:57:12 UTC.
- No release and no tag was published in any of the repositories between the rounds.

## Round 2: share of 304 answers

| Endpoint | All | Popular | Active | Quiet | Smaller |
|---|---|---|---|---|---|
| `releases?per_page=100` | 66% | 56% | 68% | 64% | 76% |
| `releases?per_page=10` | 68% | 64% | 68% | 64% | 76% |
| `releases/latest` (99 repositories) | 74.7% | 70.8% | 72% | 72% | 84% |
| `tags?per_page=100` | **100%** | 100% | 100% | 100% | 100% |

One repository has no "latest" release (404) and is left out of that row. There was no other error.

## What changed in the 200 answers

| Endpoint | 200 answers | `download_count` changed | and nothing else did | `reactions` changed |
|---|---|---|---|---|
| `releases?per_page=100` | 34 | 32 | 29 | 5 |
| `releases?per_page=10` | 32 | 30 | 28 | 4 |
| `releases/latest` | 25 | 24 | 23 | 2 |

## Round 3: `releases?per_page=100` six hours after round 1

Run at 14:56 UTC with round 1's ETags. No error. Tags were not measured again.

| Answer | All | Popular | Active | Quiet | Smaller |
|---|---|---|---|---|---|
| 200 | **43%** | 56% | 36% | 40% | 40% |
| 304 | 57% | 44% | 64% | 60% | 60% |

Of the 43 answers 200, 39 changed only in download counters or reactions, 3 had a new release and 1 had another
change with no new release.

## Conclusion

- The cause assumed in #228 is confirmed: asset download counters, and to a lesser degree reactions, change the
  ETag of a listing that has no new release.
- `releases?per_page=10` reaches 68%, below the 90% at which the ADR would have chosen option B. The tags probe
  stands.
- The slow lane reads the releases every 6 hours and is charged 43% of the time: about 0.07 charged request per check
  for a watch checked every hour (0.43 / 6), before tag changes and pending releases. That leaves room under the
  ADR's target of 0.10. The benchmark re-run measures the whole.
