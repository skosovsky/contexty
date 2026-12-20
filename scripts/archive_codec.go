//go:build ignore

// Build this offline worker twice, once against each pinned module.
// Its stdin/stdout are private pipes owned by migrate_archive.py.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	c "github.com/skosovsky/contexty"
)

func must(err error) {
	if err != nil {
		fail("codec")
	}
}
func fail(reason string)  { fmt.Fprintln(os.Stderr, reason); os.Exit(1) }
func encode(v any) []byte { b, err := json.Marshal(v); must(err); return b }
func sum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func checkBuild(mode string) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		fail("build")
	}
	for _, d := range info.Deps {
		if d.Path != "github.com/skosovsky/contexty" || d.Replace != nil {
			continue
		}
		if mode == "old" && d.Version == "v0.13.4" && d.Sum == "h1:l54qmURoTGAF3RhRIPojY7KZcq7yYkPc8ZN/cBap1ec=" {
			return
		}
		if (mode == "new" || mode == "upgrade") && d.Version == "(devel)" {
			return
		}
	}
	fail("build")
}

// The driver first verifies these exact bytes with the published decoder.
// Preserve raw host content and let the current encoder determine field order.
func upgrade(wire []byte, kind, previous string) []byte {
	var fields map[string]json.RawMessage
	must(json.Unmarshal(wire, &fields))
	var record c.SavedCompileRecord
	if kind == "saved" {
		must(json.Unmarshal(wire, &record))
		raw := fields["manifest"]
		fields = nil
		must(json.Unmarshal(raw, &fields))
	}
	if fields["revision"] != nil || fields["target_omissions"] != nil {
		fail("format")
	}
	fields["revision"] = json.RawMessage("2")
	var manifest c.CompileManifest
	must(json.Unmarshal(encode(fields), &manifest))
	if manifest.PreviousRecord != nil {
		if previous == "" {
			fail("previous")
		}
		manifest.PreviousRecord.Digest = previous
	} else if previous != "" {
		fail("previous")
	}
	manifest.Digest = ""
	var canonical any
	decoder := json.NewDecoder(bytes.NewReader(encode(manifest)))
	decoder.UseNumber()
	must(decoder.Decode(&canonical))
	manifest.Digest = sum(encode(canonical))
	if kind == "saved" {
		record.Manifest = manifest
		data, err := c.EncodeSavedRecord(record)
		must(err)
		return data
	}
	data, err := c.EncodeManifest(manifest)
	must(err)
	return data
}

func compatible(m c.CompileManifest) {
	if m.Encoding != (c.Descriptor{ID: "json", Revision: "pinned"}) || len(m.Resources) > 0 ||
		m.CompileConfiguration.OpaqueState != nil {
		fail("codec-profile")
	}
	for _, binding := range m.TraceConfiguration.Codecs {
		if binding.Kind != c.CodecProvenance || (binding.Type != "system" && binding.Type != "user") ||
			binding.Descriptor != (c.Descriptor{ID: "contexty/codec/" + binding.Type + "-provenance", Revision: "contract"}) {
			fail("codec-profile")
		}
	}
}

// Structural validation alone cannot establish codec compatibility for
// content that is never replayed (including standalone summaries).
func checkContent(content c.SavedContent) {
	codec := c.DefaultJSONSerializer()
	var ref c.ContentRef
	var err error
	switch content.Kind {
	case c.SavedMessage:
		var msg c.Message
		must(codec.Unmarshal(content.Wire, &msg))
		ref, err = c.MessageContentRef(msg, codec)
	case c.SavedArtifact:
		artifact, decodeErr := c.UnmarshalArtifactJSON(content.Wire, codec.Extensions)
		must(decodeErr)
		ref, err = c.ArtifactContentRef(artifact)
	case c.SavedText:
		return // the record decoder checks both text and canonical digest
	default:
		fail("content")
	}
	must(err)
	if ref.ID != content.Ref.ID || ref.Digest != content.Ref.Digest {
		fail("content")
	}
}

func main() {
	if len(os.Args) != 5 {
		fail("args")
	}
	mode, kind, previous, approved := os.Args[1], os.Args[2], os.Args[3], os.Args[4]
	checkBuild(mode)
	wire, err := io.ReadAll(os.Stdin)
	must(err)
	if mode == "upgrade" {
		_, err = os.Stdout.Write(upgrade(wire, kind, previous))
		must(err)
		return
	}
	var m c.CompileManifest
	var r c.SavedCompileRecord
	var round []byte
	info := map[string]any{}
	switch kind {
	case "saved":
		r, err = c.DecodeSavedRecord(wire)
		must(err)
		round, err = c.EncodeSavedRecord(r)
		must(err)
		for _, content := range r.Content {
			checkContent(content)
		}
		m = r.Manifest
	case "manifest":
		m, err = c.DecodeManifest(wire)
		must(err)
		round, err = c.EncodeManifest(m)
		must(err)
	case "compaction":
		rec, decodeErr := c.DecodeCompactionRecord(wire)
		must(decodeErr)
		round, err = c.EncodeCompactionRecord(rec)
		must(err)
		if !bytes.Equal(round, wire) || rec.Profile.Encoding != (c.Descriptor{ID: "json", Revision: "pinned"}) {
			fail("compaction")
		}
		if rec.Result != nil {
			checkContent(*rec.Result)
		}
		info["digest"] = rec.Digest
		must(json.NewEncoder(os.Stdout).Encode(info))
		return
	default:
		fail("kind")
	}
	if !bytes.Equal(wire, round) {
		fail("round-trip")
	}
	compatible(m)
	expected, err := c.ReplayExpectationFor(m)
	must(err)
	info["expectation"] = sum(encode(expected))
	var reports []any
	for _, entry := range m.EstimateReports {
		bound, err := m.EstimateFor(entry.Kind, entry.Name)
		must(err)
		reports = append(reports, []any{entry.Kind, entry.Name, bound.Manifest, bound.Report.Digest})
	}
	info["reports"] = reports
	if approved != "" {
		if approved != info["expectation"] {
			fail("expectation")
		}
		if kind == "saved" {
			result, replayErr := c.Replay(context.Background(), r, expected, c.DefaultJSONSerializer())
			if r.State == c.RecordAccepted {
				must(replayErr)
				info["replay"] = sum(
					encode(
						[]any{
							result.Outputs,
							result.WireArtifacts,
							m.Coverage,
							m.Budgets,
							m.Outputs,
							r.State,
							r.DecisionRef,
						},
					),
				)
			} else if replayErr == nil {
				fail("unexpected-replay")
			}
		}
	}
	must(json.NewEncoder(os.Stdout).Encode(info))
}
