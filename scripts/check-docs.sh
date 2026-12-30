#!/usr/bin/env bash
# Runs only the tests that read the documents: the writing rules, the structure the
# templates set, the citations, the decision log and its generated index, together with
# the tests of those checks and of the programs that rewrite citations and write the
# index. Run it after editing any document and before any suite, since it reports in
# seconds what the whole suite would report minutes later.
#
#   scripts/check-docs.sh [-v]
#
# A failing index is fixed by running `go run ./cmd/decisionindex`, and a failing
# citation's few words by `go run ./cmd/citetitles D-NNN`, each from the repository root.
set -u
cd "$(git rev-parse --show-toplevel)" || exit 2
verbose=""
[ "${1:-}" = "-v" ] && verbose="-test.v"
dir=$(mktemp -d) || exit 2
trap 'rm -rf "$dir"' EXIT
go test -c -o "$dir/cogmer.test" ./cmd/cogmer || exit 2

# The four slowest tests each read every document, so each group runs in a process of
# its own, at once, from the package's directory as go test would run it.
groups=(
  '^(TestDocumentsFollowWritingGuide|TestWritingProblems.*|TestIsDecorationSeparatesMarksFromTypography|TestWritingRulesAreIndexed)$'
  '^(TestLaterDecisionsFollowTemplate|TestStructureProblemsCatchesEachRule|TestDecisionProblemsCatchesEachRule|TestBehaviorRelianceStartsWithWhatBreaks|TestExplanationsCiteNothing|TestExplanationCitationsCatchesEachKind)$'
  '^(TestCitationsNameThingsThatExist|TestCitationProblemsCatchesEachKind|TestDecisionLogReferencesRealBehaviors)$'
  '^(TestCitationsOfNewFormDecisionsUseTheirTitles|TestDecisionFilesAreNamedForTheirHeadings|TestAreasEachSayWhatTheyCover|TestTheDecisionIndexIsWhatTheCommandWrites)$'
)
pids=()
for i in "${!groups[@]}"; do
  (cd cmd/cogmer && "$dir/cogmer.test" -test.count=1 $verbose -test.run "${groups[$i]}" > "$dir/$i.out" 2>&1) &
  pids+=($!)
done
status=0
for i in "${!pids[@]}"; do
  wait "${pids[$i]}" || status=1
  cat "$dir/$i.out"
done
go test -count=1 ${verbose:+-v} ./internal/citetitle ./internal/decisionindex ./cmd/citetitles || status=1
exit $status
