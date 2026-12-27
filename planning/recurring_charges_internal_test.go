package planning

import "testing"

func TestAreClosePairedStreams(t *testing.T) {
	makeStream := func(days ...int) []eligibleRecurringPosting {
		out := make([]eligibleRecurringPosting, len(days))
		for i, d := range days {
			out[i] = eligibleRecurringPosting{dayNum: d}
		}
		return out
	}

	cases := []struct {
		name             string
		a                []int
		b                []int
		groupHasCycleGap bool
		want             bool
	}{
		{
			name:             "same_day_monthly_with_cycle_gap",
			a:                []int{0, 30, 60},
			b:                []int{0, 30, 60},
			groupHasCycleGap: true,
			want:             true,
		},
		{
			name:             "close_paired_within_6_days_with_cycle_gap",
			a:                []int{0, 30, 60},
			b:                []int{6, 36, 66},
			groupHasCycleGap: true,
			want:             true,
		},
		{
			name:             "exact_7_day_offset_not_close_paired",
			a:                []int{0, 14, 28},
			b:                []int{7, 21, 35},
			groupHasCycleGap: true,
			want:             false,
		},
		{
			name:             "same_day_without_cycle_gap_rejected",
			a:                []int{0, 30, 60},
			b:                []int{0, 30, 60},
			groupHasCycleGap: false,
			want:             false,
		},
		{
			name:             "only_one_close_pair_rejected",
			a:                []int{0, 30, 60},
			b:                []int{0, 45, 75},
			groupHasCycleGap: true,
			want:             false,
		},
		{
			name:             "different_day_monthly_15_days_apart_rejected",
			a:                []int{3, 34, 62},
			b:                []int{18, 49, 77},
			groupHasCycleGap: true,
			want:             false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := areClosePairedStreams(makeStream(tc.a...), makeStream(tc.b...), tc.groupHasCycleGap)
			if got != tc.want {
				t.Fatalf("areClosePairedStreams(%v, %v, %v) = %v, want %v", tc.a, tc.b, tc.groupHasCycleGap, got, tc.want)
			}
		})
	}
}
