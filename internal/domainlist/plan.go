package domainlist

import (
	"errors"
	"fmt"
	"slices"
	"sort"
)

type Input struct {
	Local        *LocalFile
	Remote       []string
	OtherSection string
}

// PreparedLocal holds the validated indexes across the remote read.
type PreparedLocal struct {
	file      *LocalFile
	positives map[string]string
	negatives map[string]Negative
}

func BuildPlan(in Input) (*Plan, error) {
	local, err := in.Local.Prepare()
	if err != nil {
		return nil, err
	}
	remoteSet := make(map[string]struct{}, len(in.Remote))
	for _, pattern := range in.Remote {
		remoteSet[pattern] = struct{}{}
	}
	return local.buildPlan(in.Remote, remoteSet, in.OtherSection)
}

func (local *PreparedLocal) BuildPlan(remoteData []byte, filename, otherSection string) (*Plan, error) {
	patterns, remoteSet, err := parseRemote(remoteData, filename)
	if err != nil {
		return nil, err
	}
	return local.buildPlan(patterns, remoteSet, otherSection)
}

func (local *PreparedLocal) buildPlan(remote []string, remoteSet map[string]struct{}, otherSection string) (*Plan, error) {
	localFile := local.file
	if localFile.HasSections && otherSection == "" {
		return nil, errors.New("other_section must be set when the local file has sections")
	}
	positives, negatives := local.positives, local.negatives

	final := make(map[string]string, len(positives)+len(remoteSet))
	for pattern, section := range positives {
		final[pattern] = section
	}
	for _, pattern := range remote {
		if _, ok := final[pattern]; ok {
			continue
		}
		if _, ok := negatives[pattern]; ok {
			continue
		}
		final[pattern] = otherSection
	}

	if len(final) == 0 && len(remoteSet) > 0 {
		return nil, errors.New("refusing to write an empty domain list")
	}

	plan := &Plan{
		HasSections: localFile.HasSections,
		Preamble:    append([]string(nil), localFile.Preamble...),
		Warnings:    negativeWarnings(localFile, positives, remoteSet),
	}
	if localFile.HasSections {
		plan.Sections = mergeSections(localFile, otherSection, final)
	} else {
		plan.Flat = sortedKeys(final)
	}

	plan.RouterAdded = subtract(final, remoteSet)
	plan.LocalAdded = subtract(final, positives)
	// Only remote patterns rejected by deletion directives can be absent from final.
	plan.RouterRemoved = removedPatterns(negatives, remoteSet, final)
	plan.LocalRemoved = slices.Clone(plan.RouterRemoved)
	plan.LocalMoved = movedPatterns(positives, negatives, remoteSet)

	return plan, nil
}

func negativeWarnings(localFile *LocalFile, positives map[string]string, remoteSet map[string]struct{}) []string {
	warnings := make([]string, 0)
	for _, negative := range localFile.Negatives {
		if section, ok := positives[negative.Pattern]; ok && section == negative.Section {
			if localFile.HasSections {
				warnings = append(warnings, fmt.Sprintf("redundant deletion directive in section %q: -%s", negative.Section, negative.Pattern))
			} else {
				warnings = append(warnings, fmt.Sprintf("redundant deletion directive in flat list: -%s", negative.Pattern))
			}
			continue
		}
		if _, ok := positives[negative.Pattern]; ok {
			continue
		}
		if _, ok := remoteSet[negative.Pattern]; ok {
			continue
		}
		warnings = append(warnings, "deletion target not found: -"+negative.Pattern)
	}
	return warnings
}

func mergeSections(localFile *LocalFile, otherSection string, final map[string]string) []PlanSection {
	bySection := make(map[string][]string, len(localFile.Sections)+1)
	for pattern, section := range final {
		bySection[section] = append(bySection[section], pattern)
	}

	sections := make([]PlanSection, 0, len(localFile.Sections)+1)
	for _, section := range localFile.Sections {
		if section.Name == otherSection {
			continue
		}
		sections = append(sections, PlanSection{
			Name:     section.Name,
			Comments: append([]string(nil), section.Comments...),
			Patterns: sortedPatterns(bySection[section.Name]),
		})
	}

	merged := PlanSection{Name: otherSection, Patterns: sortedPatterns(bySection[otherSection])}
	for _, section := range localFile.Sections {
		if section.Name == otherSection {
			merged.Comments = append([]string(nil), section.Comments...)
		}
	}
	return append(sections, merged)
}

func removedPatterns(negatives map[string]Negative, remoteSet map[string]struct{}, finalSet map[string]string) []string {
	removed := []string{}
	for pattern := range negatives {
		if _, ok := remoteSet[pattern]; !ok {
			continue
		}
		if _, ok := finalSet[pattern]; ok {
			continue
		}
		if len(removed) == 0 {
			removed = make([]string, 0, min(len(negatives), len(remoteSet)))
		}
		removed = append(removed, pattern)
	}
	sort.Strings(removed)
	return removed
}

func movedPatterns(positives map[string]string, negatives map[string]Negative, remoteSet map[string]struct{}) []Move {
	moves := make([]Move, 0)
	for pattern, section := range positives {
		if _, ok := remoteSet[pattern]; !ok {
			continue
		}
		negative, ok := negatives[pattern]
		if !ok || negative.Section == section {
			continue
		}
		moves = append(moves, Move{Pattern: pattern, From: negative.Section, To: section})
	}
	sort.Slice(moves, func(i, j int) bool { return moves[i].Pattern < moves[j].Pattern })
	return moves
}

func sortedPatterns(patterns []string) []string {
	sorted := append([]string(nil), patterns...)
	sort.Strings(sorted)
	return sorted
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func subtract[A, B any](from map[string]A, exclude map[string]B) []string {
	result := make([]string, 0, max(0, len(from)-len(exclude)))
	for pattern := range from {
		if _, ok := exclude[pattern]; ok {
			continue
		}
		result = append(result, pattern)
	}
	sort.Strings(result)
	return result
}

func (localFile *LocalFile) Prepare() (*PreparedLocal, error) {
	if localFile == nil {
		return nil, errors.New("local domain list is empty")
	}
	positives := make(map[string]string, len(localFile.Flat))
	for _, section := range localFile.Sections {
		for _, pattern := range section.Entries {
			if previous, ok := positives[pattern]; ok {
				return nil, fmt.Errorf("duplicate positive pattern %q in sections %q and %q", pattern, previous, section.Name)
			}
			positives[pattern] = section.Name
		}
	}
	for _, pattern := range localFile.Flat {
		if _, ok := positives[pattern]; ok {
			return nil, fmt.Errorf("duplicate positive pattern %q", pattern)
		}
		positives[pattern] = ""
	}

	negatives := make(map[string]Negative, len(localFile.Negatives))
	for _, negative := range localFile.Negatives {
		if _, ok := negatives[negative.Pattern]; ok {
			return nil, fmt.Errorf("duplicate deletion directive: -%s", negative.Pattern)
		}
		negatives[negative.Pattern] = negative
	}

	return &PreparedLocal{file: localFile, positives: positives, negatives: negatives}, nil
}
