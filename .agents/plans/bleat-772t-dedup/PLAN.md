---
name: bleat-772t-dedup
description: Dedup CLI↔facade verb policy (parseDepSpec, default-status, state-change render) + Update drift test + ListReady invariant
status: completed
---

# bleat-772t — Dedup CLI↔facade verb policy

Claimed, in_progress. Proven pattern: cli already imports facade `bleat` and delegates (cmdReady→bleat.CapReady, cmdSearch→bleat.SearchDefaultLimit).

## Duplication map (verified)
- `depSpec`/`parseDepSpec`: byte-identical in `create.go:178-209` (facade) and `internal/cli/verbs.go:41-72` (cli).
- default-status sets: cli `filterFrom` (verbs2.go:38-45) hardcodes open / open+in_progress; facade `DefaultListFilter`/`DefaultReadyFilter` (query.go) already encode them.
- state-change render: cli `renderStateChange` (verbs2.go:166) and MCP `stateChangeJSON` (tools_issue.go:265) both do fresh-index→gather-found→ShowJSON.
- `Store.Update` (update.go) vs cli `cmdUpdate` (verbs2.go:48): same policy, DELIBERATELY different flag wording (docs/MCP.md:32 documents `invalid --status` vs `invalid status value`). CLI contract (docs/API.md:71) pins exit codes, not exact strings; MCP/compose tests pin facade wording.
- `Index.ListReady` (derive.go:225) retains a Filter.Limit truncation branch both ready surfaces bypass (they cap via bleat.CapReady on an uncapped filter).

## Approach (low-risk; no public-contract change)
1. **dep-spec**: export facade `DepSpec{ID,Typ,Explicit,Reverse}` + `ParseDepSpec(raw)`; facade Create uses it; cli cmdCreate (and any other cli user) delegates, delete cli's copy.
2. **default-status**: cli filterFrom delegates to bleat.DefaultReadyFilter/DefaultListFilter (Filter is a store alias). Add bleat import to verbs2.go.
3. **state-change**: hoist gather into a facade leaf (e.g. `(*Store).StateChange(ids) ([]*Issue,*Index,error)`); cli renderStateChange + MCP stateChangeJSON delegate, each keeping its own json/line presentation.
4. **Update**: DO NOT unify wording (documented contract). Add a cross-spelling **drift test** running identical scenarios through cli cmdUpdate and facade Update, asserting consistent accept/reject + exit-code class, ignoring flag spelling. Guards divergence without a contract change.
5. **ListReady invariant**: comment the bypassed truncation branch + a test asserting ready surfaces pass an uncapped filter and cap via CapReady.

## Gates
- Preserve ALL existing tests, CLI exit codes, documented wording. Facade stdlib-only. No go-floor change.
- go build ./... + go test ./... + gofmt green.
- Large diff → full review_panel before apply (deepseek 402 risk: retry fold once; developer via qwen/qwen4-max).
- Owner gates commit/push. chore: tracker commit carries 772t closure + e73 comment + vfq2 artifact.
