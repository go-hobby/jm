package api

import "fmt"

const expansionConfirmationThreshold = 512

type columnExpansionPlan struct {
	Table                string `json:"table"`
	Column               string `json:"column"`
	OriginalLength       int    `json:"original_length"`
	ExpandedLength       int    `json:"expanded_length"`
	RequiresConfirmation bool   `json:"requires_confirmation"`
}

// fixedExpandedColumnLength restores the legacy DataSafe fixed expansion rule.
// It is intentionally not based on sampled data length; users asked to keep the
// predictable rule and require an explicit confirmation above 512 characters.
func fixedExpandedColumnLength(columnName string, originalLength int, likeSupported bool, dilatation int8, customLength int) (int, error) {
	if dilatation == 0 {
		return originalLength, nil
	}
	if dilatation != 1 && dilatation != 2 {
		return 0, fmt.Errorf("扩展长度方式参数错误")
	}
	if originalLength <= 0 {
		originalLength = 64
	}
	if dilatation == 2 {
		custom, err := resolveCustomLength(originalLength, customLength)
		if err != nil {
			return 0, err
		}
		return custom, nil
	}

	exp := 3
	if likeSupported {
		exp = 5
	}
	if originalLength >= 128 {
		exp = 4
	}
	number := originalLength * exp
	switch {
	case number <= 256:
		number = 255
	case number <= 512:
		number = 512
	case number <= 1024:
		number = 1024
	default:
		number = 1024
	}
	if _, ok := columnsMapping[columnName]; ok {
		if likeSupported {
			number = 320
		} else {
			number = 255
		}
	}
	// Adding a strategy must never shorten an existing column, for example a
	// column previously expanded to VARCHAR(4000) by an older migration.
	if number < originalLength {
		number = originalLength
	}
	return number, nil
}

func expansionRequiresConfirmation(originalLength, expandedLength int) bool {
	return expandedLength > expansionConfirmationThreshold && expandedLength > originalLength
}

func expansionPlansNeedConfirmation(plans []columnExpansionPlan) bool {
	for _, plan := range plans {
		if plan.RequiresConfirmation {
			return true
		}
	}
	return false
}

func expansionConfirmationLabels(plans []columnExpansionPlan) []string {
	labels := make([]string, 0)
	for _, plan := range plans {
		if plan.RequiresConfirmation {
			labels = append(labels, fmt.Sprintf("%s.%s(%d→%d)", plan.Table, plan.Column, plan.OriginalLength, plan.ExpandedLength))
		}
	}
	return labels
}
