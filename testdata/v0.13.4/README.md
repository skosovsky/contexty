# Published v0.13.4 control

Synthetic external consumer of contexty and integration/chat v0.13.4
(commit d542e863a1844bbe160abbc1587399b208472ef7) with prompty v0.15.0.
Copy the three .txt files into a fresh empty directory removing that suffix.
Create a separate output directory. Run
`GOWORK=off OUT=/absolute/output go test -v -count=1 .` in the consumer.
Compare the generated JSON files against SHA256SUMS with `shasum -a 256 -c`
in the output directory. Never overwrite the originals during verification.

Each *.bad.json must fail decoding due to a changed schema or digest.
Every other JSON file must decode and encode byte-for-byte on the original
version. The manifest has no targets. The proposed, accepted and superseded
records represent three distinct host decisions on that compilation.
The accepted chain record references it via PreviousRecord and adds small.
The target manifest is also stored separately. The two summary files preserve
the proposed and accepted versions of a single compaction. The state and chat
checkpoints include synthetic history. Chat export at Unix time 100 must
preserve mandatory provider data, source IDs and annotations.
