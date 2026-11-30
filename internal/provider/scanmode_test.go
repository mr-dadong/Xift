package provider

import "testing"

// TestEffectiveScanMode covers the tier resolution rules, including the
// back-compat hint used by hand-built VolumeInfo values.
func TestEffectiveScanMode(t *testing.T) {
	cases := []struct {
		name string
		vol  VolumeInfo
		want ScanMode
	}{
		{
			name: "probed journal wins",
			vol:  VolumeInfo{ScanMode: ScanModeJournal},
			want: ScanModeJournal,
		},
		{
			name: "probed batch wins over NTFS hint",
			vol:  VolumeInfo{ScanMode: ScanModeBatch, FSType: "NTFS", SupportsJournal: true},
			want: ScanModeBatch,
		},
		{
			name: "probed basic",
			vol:  VolumeInfo{ScanMode: ScanModeBasic},
			want: ScanModeBasic,
		},
		{
			name: "unspecified NTFS with journal hint keeps legacy journal tier",
			vol:  VolumeInfo{FSType: "NTFS", SupportsJournal: true},
			want: ScanModeJournal,
		},
		{
			name: "unspecified non-NTFS defaults to batch",
			vol:  VolumeInfo{FSType: "exFAT"},
			want: ScanModeBatch,
		},
		{
			name: "unspecified NTFS without journal hint defaults to batch",
			vol:  VolumeInfo{FSType: "NTFS"},
			want: ScanModeBatch,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.vol.EffectiveScanMode(); got != tc.want {
				t.Fatalf("EffectiveScanMode() = %q, want %q", got, tc.want)
			}
		})
	}
}
