package image

import "strings"

// WithTagSuffix appends suffix to the tag, or uses suffix as the entire tag.
func WithTagSuffix(reference, suffix string) string {
	tagSeparator := strings.LastIndexByte(reference, ':')
	if tagSeparator <= strings.LastIndexByte(reference, '/') {
		return reference + ":" + suffix
	}
	if tagSeparator == len(reference)-1 {
		return reference + suffix
	}
	return reference + "-" + suffix
}
