package contexty

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOptionalProfile(t *testing.T) {
	// Arrange.
	id := Descriptor{ID: "fixture", Revision: "1"}
	profile := EstimateProfile{Estimator: id, Model: id, Method: id, Encoding: id}
	m := CompileManifest{
		Encoding:        id,
		TargetOmissions: map[string]TargetOmission{"small": {Stage: BudgetStrict, Limit: 2, Required: 3}},
		Budgets:         []ManifestBudget{{Kind: ManifestTargetOutput, Target: "small", ReportProfile: &profile}},
	}
	require.NoError(t, validateManifestEstimateReports(m))
	// Act.
	profile.Encoding.Revision = "other"
	err := validateManifestEstimateReports(m)
	// Assert.
	require.ErrorIs(t, err, ErrStaleEstimate)
	profile.Encoding = id
	profile.Model = Descriptor{}
	require.Error(t, validateManifestEstimateReports(m))
}

func TestOptionalOutputShape(t *testing.T) {
	// Arrange.
	out := ManifestOutput{
		Kind:     ManifestTargetOutput,
		Name:     "classifier",
		Text:     &ContentRef{ID: "target/classifier/text"},
		Segments: []ManifestSegment{{Name: "messages"}},
	}
	m := CompileManifest{
		CompileConfiguration: CompileConfiguration{Outputs: []OutputConfiguration{{Kind: out.Kind, Name: out.Name}}},
	}
	require.True(t, m.outputShape(out))
	main := ManifestOutput{Kind: ManifestMainOutput, Name: "main"}
	for _, name := range snapshotSegmentOrder() {
		main.Segments = append(main.Segments, ManifestSegment{Name: string(name)})
	}
	require.True(t, m.outputShape(main))
	// Act.
	main.Text, out.Text = out.Text, nil
	// Assert.
	require.False(t, m.outputShape(main))
	require.False(t, m.outputShape(out))
}
