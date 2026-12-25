package sharepatch

import (
	"errors"
	"math/big"

	"github.com/shopspring/decimal"
)

const (
	linear          = "linear"
	nonlinearV1     = "nonlinear_v1"
	weightPrecision = 48
)

// The same values are serialized into the cycle snapshot at settlement.
var nonlinearParameters = struct {
	Threshold   decimal.Decimal `json:"threshold_multiplier"`
	Surcharge   decimal.Decimal `json:"surcharge_factor"`
	Minimum     decimal.Decimal `json:"minimum_factor"`
	Epsilon     decimal.Decimal `json:"minimum_epsilon"`
	Slope       decimal.Decimal `json:"minimum_slope"`
	MaxDiscount decimal.Decimal `json:"max_discount_rate"`
}{
	Threshold:   decimal.RequireFromString("1.4"),
	Surcharge:   decimal.RequireFromString("0.35"),
	Minimum:     decimal.RequireFromString("0.1"),
	Epsilon:     decimal.RequireFromString("0.005"),
	Slope:       decimal.RequireFromString("0.5"),
	MaxDiscount: decimal.RequireFromString("0.5"),
}

// nonlinearWeights receives validated USD units after external adjustments.
// All weights use the same fixed-point scale so allocateCents can compare
// integer remainders directly. No CNY rounding takes place here.
func nonlinearWeights(inputs []allocationInput, total *big.Int) []allocationInput {
	var active int64
	for _, row := range inputs {
		if row.Units.Sign() > 0 {
			active++
		}
	}
	if active < 2 {
		return inputs
	}

	p := nonlinearParameters
	n, sum := decimal.NewFromInt(active), decimal.NewFromBigInt(total, 0)
	k := p.Threshold
	type adjustment struct{ q, extra, excess decimal.Decimal }
	rows := make([]adjustment, len(inputs))
	extra, excess := decimal.Zero, decimal.Zero
	for i, row := range inputs {
		q := decimal.NewFromBigInt(row.Units, 0).Mul(n).DivRound(sum, weightPrecision)
		rows[i].q = q
		switch {
		case q.GreaterThan(k):
			rows[i].excess = q.Sub(k)
			excess = excess.Add(rows[i].excess)
		case q.IsPositive() && q.LessThan(k):
			// sqrt(q/k) at 48 fractional places via integer square root.
			scaled := q.DivRound(k, 2*weightPrecision).Shift(2 * weightPrecision).BigInt()
			root := decimal.NewFromBigInt(new(big.Int).Sqrt(scaled), -weightPrecision)
			curve := p.Surcharge.Mul(root).Mul(k.Sub(q))
			minimum := p.Minimum.Mul(k).Mul(q).DivRound(q.Add(p.Epsilon.Mul(k)), weightPrecision).
				Sub(decimal.NewFromInt(1).Sub(p.Slope).Mul(q))
			rows[i].extra = decimal.Max(curve, minimum)
			extra = extra.Add(rows[i].extra)
		}
	}
	if extra.IsZero() || excess.IsZero() {
		return inputs // Preserve exact linear remainder ties.
	}
	distributed := decimal.Min(extra, p.MaxDiscount.Mul(excess))
	scale := distributed.DivRound(extra, weightPrecision)
	rate := distributed.DivRound(excess, weightPrecision)
	weights := make([]allocationInput, len(inputs))
	for i, row := range rows {
		w := row.q.Add(scale.Mul(row.extra)).Sub(rate.Mul(row.excess))
		weights[i] = allocationInput{UserID: inputs[i].UserID, Units: w.Shift(weightPrecision).Round(0).BigInt()}
	}
	return weights
}

// Keep the raw units and usage ratio separate from the weights used to bill.
// Both allocations are ordered by user ID by allocateCents.
func allocateBill(users []userUsage, cents int64, mode string, preview bool) (map[int64]allocation, *big.Int, error) {
	if mode != linear && mode != nonlinearV1 {
		return nil, nil, errors.New("不支持的分摊模式")
	}
	if preview && len(users) == 0 {
		return nil, new(big.Int), nil
	}
	inputs := make([]allocationInput, len(users))
	for i, user := range users {
		units, err := decimalUnits(user.USDUsage)
		if err != nil {
			return nil, nil, err
		}
		inputs[i] = allocationInput{UserID: user.ID, Units: units}
	}
	rows, total, err := allocateCents(inputs, cents)
	if err != nil {
		return nil, nil, err
	}
	if total.Sign() == 0 && mode == nonlinearV1 && !preview && cents > 0 {
		return nil, nil, errors.New("本池用量为零，无法按非线性模式分摊非零总额，请核对用量或调整总额")
	}
	if total.Sign() > 0 && (preview || mode == nonlinearV1) {
		weighted, _, err := allocateCents(nonlinearWeights(inputs, total), cents)
		if err != nil {
			return nil, nil, err
		}
		for i, fee := range weighted {
			if mode == nonlinearV1 {
				rows[i].Cents = fee.Cents
				rows[i].FeeRatio = fee.FeeRatio
			} else {
				amount := formatCNY(fee.Cents)
				rows[i].TrialCNY = &amount
			}
		}
	}
	byID := make(map[int64]allocation, len(rows))
	for _, row := range rows {
		byID[row.UserID] = row
	}
	return byID, total, nil
}
