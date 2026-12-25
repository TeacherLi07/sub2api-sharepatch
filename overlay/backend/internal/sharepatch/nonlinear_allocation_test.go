package sharepatch

import (
	"math/big"
	"math/rand"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestNonlinearReferenceBill(t *testing.T) {
	usage := []string{"216.01", "200", "85.89", "60", "50", "30", "17.57", "10", "10", "4.60", "1.36", "0.61", "0"}
	want := []int64{18382, 17179, 8606, 6742, 5950, 4155, 2838, 1905, 1904, 1115, 700, 524, 0}
	users := make([]userUsage, len(usage))
	for i, usd := range usage {
		users[len(users)-1-i] = userUsage{ID: int64(i + 1), USDUsage: usd}
	}
	trial, total, err := allocateBill(users, 70000, linear, true)
	if err != nil || unitsDecimal(total) != "686.04000000" {
		t.Fatalf("trial total %v, err %v", total, err)
	}
	for _, preview := range []bool{true, false} {
		rows, _, err := allocateBill(users, 70000, nonlinearV1, preview)
		if err != nil {
			t.Fatal(err)
		}
		var sum int64
		for i, cents := range want {
			id := int64(i + 1)
			row := rows[id]
			sum += row.Cents
			if row.Cents != cents || trial[id].TrialCNY == nil || *trial[id].TrialCNY != formatCNY(cents) {
				t.Errorf("user %d: got %d cents, want %d", id, row.Cents, cents)
			}
			if row.TrialCNY != nil || row.Units.Cmp(trial[id].Units) != 0 || !row.UsageRatio.Equal(trial[id].UsageRatio) {
				t.Errorf("usage or trial mismatch for user %d", id)
			}
		}
		if sum != 70000 {
			t.Fatalf("cents = %d", sum)
		}
	}
	locked, _, err := allocateBill(users, 70000, linear, false)
	if err != nil || locked[1].Cents != trial[1].Cents || locked[1].Cents == want[0] || locked[1].TrialCNY != nil {
		t.Fatalf("linear settlement affected by trial: %v, %v", locked[1], err)
	}
}

func TestNonlinearCapFallbackAndProration(t *testing.T) {
	// q = 1.5 and 0.5. Only half the excess 0.1 can be redistributed.
	users := []userUsage{{ID: 1, USDUsage: "3"}, {ID: 2, USDUsage: "1"}, {ID: 3, USDUsage: "0"}}
	rows, total, err := allocateBill(users, 20000, nonlinearV1, true)
	if err != nil || rows[1].Cents != 14500 || rows[2].Cents != 5500 || rows[3].Cents != 0 {
		t.Fatalf("cap: %v, %v", rows, err)
	}
	rows, total, err = allocateBill(users, 2, nonlinearV1, true)
	if err != nil {
		t.Fatal(err)
	}
	// 0.55 cents rounded to one cent by largest remainder, then halved.
	for _, elapsed := range []time.Duration{time.Hour, 2 * time.Hour} {
		full, partial := currentCNYEstimates(rows[2], total, 2, elapsed, 2*time.Hour, nonlinearV1)
		if *full != "0.01" || *partial != "0.01" {
			t.Fatalf("estimates: %v, %v", *full, *partial)
		}
	}
	for _, pair := range [][2]string{{"1", "0"}, {"1", "1"}, {"2", "1"}, {"7", "3"}} {
		users[0].USDUsage, users[1].USDUsage = pair[0], pair[1]
		got, _, err := allocateBill(users, 101, nonlinearV1, true)
		if err != nil {
			t.Fatal(err)
		}
		original, _, err := allocateBill(users, 101, linear, false)
		if err != nil {
			t.Fatal(err)
		}
		for id, row := range got {
			if row.Cents != original[id].Cents || !row.FeeRatio.Equal(row.UsageRatio) {
				t.Fatalf("fallback: %v, %v", pair, row)
			}
		}
	}
}

func TestNonlinearDistributionProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for sample := 0; sample < 100; sample++ {
		users := make([]userUsage, 2+rng.Intn(20))
		scaled := make([]userUsage, len(users))
		var active int64
		for i := range users {
			units := big.NewInt(int64(rng.Intn(1000000) + 1))
			if i == 0 {
				units.SetInt64(0)
			} else {
				active++
			}
			users[i] = userUsage{ID: int64(i), USDUsage: unitsDecimal(units)}
			scaled[i] = userUsage{ID: int64(i), USDUsage: unitsDecimal(units.Mul(units, big.NewInt(123456)))}
		}
		cents := rng.Int63()
		rows, _, err := allocateBill(users, cents, nonlinearV1, false)
		if err != nil {
			t.Fatal(err)
		}
		other, _, err := allocateBill(scaled, cents, nonlinearV1, false)
		if err != nil {
			t.Fatal(err)
		}
		var sum int64
		for id, row := range rows {
			sum += row.Cents
			if row.Cents != other[id].Cents || (id == 0 && row.Cents != 0) ||
				row.FeeRatio.Mul(decimal.NewFromInt(2)).LessThan(row.UsageRatio) ||
				row.FeeRatio.Sub(row.UsageRatio).Mul(decimal.NewFromInt(active)).GreaterThan(decimal.RequireFromString("0.1887")) {
				t.Fatalf("sample %d: invalid fee for %v", sample, row)
			}
			for _, lower := range rows {
				if row.Units.Cmp(lower.Units) <= 0 {
					continue
				}
				if row.Cents < lower.Cents || !row.FeeRatio.GreaterThan(lower.FeeRatio) ||
					row.FeeRatio.Mul(decimal.NewFromBigInt(lower.Units, 0)).GreaterThan(lower.FeeRatio.Mul(decimal.NewFromBigInt(row.Units, 0)).Add(decimal.New(1, -12))) {
					t.Fatalf("sample %d: non-monotone %v, %v", sample, row, lower)
				}
			}
		}
		if sum != cents {
			t.Fatalf("sample %d: total %d, want %d", sample, sum, cents)
		}
	}
}
