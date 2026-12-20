# Retention and compaction budget contract

This is a clear break: `Summarizer.Summarize` receives `SummaryRequest`, and
`BudgetPipeline.Apply` / `ApplyWithLimit` return `BudgetResult`. Role retention
moves from `DropHeadConfig.ProtectedRoles` to `BudgetConfig.Retention.Roles`.
There is no legacy callback or strategy-specific protection mode.

## Required content

`RetentionPolicy` selects mandatory messages by ID, exact `ContentRef`, or role.
Selectors are unioned; an explicit ID/ref absent from the budget input is an
error. Every mandatory message, including expanded round participants and rolling
or pending tails, needs a stable, unique ID. Anonymous optional messages are allowed.
References include the entire
message content and metadata, using the trace codec, reporter codec, or default
semantic codec (in that order). Missing host codecs fail explicitly.

Any selected participant protects its complete tool round. Pending tool rounds
and the chronological rolling tail remain protected independently of selectors.
Retention means byte/semantic preservation, not trust or authorization.

Mandatory messages are excluded from summarization and eviction callback inputs.
They remain in original order. A summary of noncontiguous evictable messages is
placed at the first evictable position; retained messages keep their relative
chronology. Eviction results are merged at their original positions. A callback
cannot reuse or replace a retained ID. When merging interleaved required content,
eviction must return an unchanged input subsequence; only summarization may
introduce a replacement message. The final output
must preserve all mandatory messages exactly. A remainder fully protected by explicit retention alone
returns `ErrRetentionExceedsBudget`. A mixed remainder can instead return
`ErrBudgetExceeded`. A violated selection or preservation rule
returns `ErrInvalidRetention`. `MinMessages` cannot delete mandatory content.

## Hard capacity and soft compaction

The hard limit is the effective capacity for the complete compiled request,
including fixed sections and Pending/CurrentTurn. Fixed sections and active events
participate in the aggregate estimate and cannot be evicted. Standalone Apply uses
its supplied block; ApplyWithLimit accepts a caller-selected lower effective limit.
The initial fitting request is retained unless soft compaction is explicitly enabled. `CompactionPolicy` has a
pinned descriptor and integer `TriggerPercent` / `TargetPercent` in 1..100, with
target <= trigger. Both are percentages of this hard effective capacity, rounded
down without multiplication overflow. Compile percentages apply to the whole
request capacity, not a separately reduced history capacity. Nil policy triggers only on hard overflow
and targets the hard limit. A configured policy requires a summarizer.

Compaction starts when the initial input exceeds the trigger, or the hard limit.
An input at or below the trigger is returned without a summary call. Protected
content is never deleted to reach the soft target. Its cost is subtracted from
the hard and target capacities before constructing `SummaryRequest`.

`SummaryRequest.Messages` is owned input; `MaxTokens` is the hard remaining
capacity and `TargetTokens` is the nonnegative desired remaining capacity.
`Purpose` is the compaction/rolling/capture policy descriptor, or the intrinsic
whole-block summary descriptor. The host owns the summarization algorithm and
semantic requirements. At most one summary call occurs. A result exceeding its
hard maximum fails instead of silently deleting that summary. A result above
the soft target but within the hard maximum succeeds with `TargetReached=false`.
When required content alone exceeds the target, the summary target is zero;
the same hard-capacity rule still applies. Nonadditive estimates are checked
again on the complete merged output.

`BudgetResult` returns messages and `BudgetDecision`: actual hard/trigger/target
capacities, initial/final counts, protected content refs, summary request limits,
whether compaction ran and whether the soft target was reached. Decisions are
also returned by compilation per main/target channel, including without record
capture. They describe the budget stage; the independently final-counted output
may change after later patches/formatters.

## Identity and replay

Retention selectors, compaction policy, actual required refs and budget decision
participate in compile manifest identity. Captured compaction records include
the summary request and retention/compaction execution configuration. Exact
replay validates the current expectation and restores accepted saved outputs;
it does not repeat summarization, estimation or eviction. Callback mutations
cannot change source snapshots or configuration. Invalid policy is rejected
before callbacks and state loading.

No model prompts, relevance scoring, retrieval, automatic blob writes, provider
tokenizers or repeated LLM retries are implemented by this contract. Counts keep
the estimator's declared quality; successful budgeting is not a guarantee of
provider-exact tokenization.

## Estimator and eviction boundaries

Supply a nonnil estimator explicitly, including for tests. Nil/typed-nil estimators,
negative built-in weights and negative DropHead.MinMessages fail before callbacks.
MinMessages is the minimum nonempty optional block size; it protects no messages.
Use RetentionPolicy for protection. Zero nontext weight selects the documented
fallback; negative weights are invalid. Char estimators reject binary tool payloads
and explicit media they cannot count. FixedEstimator is a structural approximation.

Configure built-in weights when constructing the pipeline. They are private
for the life of the pipeline. Use TokenEstimator methods in a strategy. Each
invocation receives its own copy of mutable built-in settings, including the
character ratio and non-text cost. The final count uses the pipeline settings.
The host owns custom implementations and state captured by tool counters.
Keep those stable and safe for concurrent use.

Counts and weights are nonnegative, have matching lengths and coherent checked sums.
Overflow or inconsistency returns ErrInconsistentEstimate; input/count errors retain
ErrTokenCountFailed wrapping. Host callback arguments and returned weights are owned;
cancellation is checked around callback execution. Quotient/remainder ceiling division
avoids overflowing addition. Built-in additive counters retain the bounded fast path.
Host counters and composed requests are re-estimated on complete eviction candidates.
Custom strategies still receive only optional content, their bounded allowance and
the estimator port; arbitrary nonadditive costs do not imply an optimal subset solver.
A final aggregate count verifies their composed output, including all protected data.
No callback's claim of success bypasses final admission.

## Budget failures

Use `var failure *contexty.BudgetFailure` and `errors.As(err, &failure) && failure != nil`.
Channel is ManifestMainOutput or ManifestTargetOutput. Target is empty for
main. Stage identifies the measurement: required content, strict admission,
truncation, summary, recomposed output, selection or final verification
after formatting. Unit is BudgetTokens. Limit and Required describe the
same block at that stage, including any reservation already subtracted.
Read LimitKnown and RequiredKnown independently. A known zero is a real
measurement. A missing value cannot be inferred from a zero field.
The required stage measures the protected set together. Mixed protections
do not identify an individual message as the cause. If pending input accounts
for the entire required set, the measured cost is reused. Inactive role
rules cannot change that attribution.

Unwrap retains the original sentinel for errors.Is. Error() is a fixed
diagnostic. Treat structured fields and underlying callback errors as
private data. Observer callbacks keep their existing ID contract. No new
observer event or measurement is needed. A host callback may itself return
a budget error. Its type alone never authorizes dropping an output.
