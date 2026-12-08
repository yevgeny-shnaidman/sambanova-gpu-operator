package image

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestImage(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Image Suite")
}

var _ = DescribeTable("WithTagSuffix", func(reference, suffix, expected string) {
	Expect(WithTagSuffix(reference, suffix)).To(Equal(expected))
},
	Entry("uses the suffix as the tag for an untagged image",
		"snd", "1.2.3", "snd:1.2.3"),
	Entry("appends the suffix to an existing tag with a hyphen",
		"registry.example.com/snd:abi", "1.2.3", "registry.example.com/snd:abi-1.2.3"),
	Entry("uses the suffix as the tag after an empty tag separator",
		"registry.example.com/snd:", "1.2.3", "registry.example.com/snd:1.2.3"),
	Entry("keeps the registry port separate from the tag",
		"registry.example.com:5000/snd", "1.2.3", "registry.example.com:5000/snd:1.2.3"),
	Entry("preserves the kernel version placeholder in the suffix",
		"registry.example.com:5000/drivers:ubi9", "1.2.3-$KERNEL_VERSION",
		"registry.example.com:5000/drivers:ubi9-1.2.3-$KERNEL_VERSION"),
)
