package path

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"

	test_utils "kubevirt.io/ssp-operator/internal/template-validator/validation/test-utils"
)

var _ = Describe("Path", func() {
	Context("The JSONPATH filter", func() {
		It("Should detect non-jsonpaths", func() {
			testStrings := []string{
				"string-literal",
				"$.spec.domain.resources.requests.memory",
			}
			for _, s := range testStrings {
				p, err := NewJSONPathFromString(s)
				Expect(p).To(Equal(""))
				Expect(err).To(Equal(ErrInvalidJSONPath))
			}
		})

		It("Should detect non-jsonpaths on creation", func() {
			testStrings := []string{
				"string-literal",
				"$.spec.domain.resources.requests.memory",
			}
			for _, s := range testStrings {
				p, err := New(s)
				Expect(p).To(BeNil())
				Expect(err).To(Equal(ErrInvalidJSONPath))
			}
		})

		It("Should mangle valid JSONPaths", func() {
			expected := "{.spec.template.spec.domain.resources.requests.memory}"
			testStrings := []string{
				"jsonpath::$.spec.domain.resources.requests.memory",
				"jsonpath::.spec.domain.resources.requests.memory",
			}
			for _, s := range testStrings {
				p, err := NewJSONPathFromString(s)
				Expect(p).To(Equal(expected))
				Expect(err).ToNot(HaveOccurred())
			}
		})
	})

	Context("With invalid path", func() {

		var (
			vmCirros *kubevirtv1.VirtualMachine
		)

		BeforeEach(func() {
			vmCirros = test_utils.NewVMCirros()
		})

		It("Should return error", func() {
			p, err := New("jsonpath::.spec.this.path.does.not.exist")
			Expect(p).To(Not(BeNil()))
			Expect(err).ToNot(HaveOccurred())

			_, err = p.Find(vmCirros)
			Expect(err).To(Equal(ErrInvalidJSONPath))
		})

		It("Should detect malformed path", func() {
			p, err := New("jsonpath::random56junk%(*$%&*()")
			Expect(p).To(BeNil())
			Expect(err).To(HaveOccurred())
		})
	})

	Context("With valid paths", func() {

		var (
			vmCirros *kubevirtv1.VirtualMachine
		)

		BeforeEach(func() {
			vmCirros = test_utils.NewVMCirros()
		})

		It("Should provide some integer results", func() {
			s := "jsonpath::.spec.domain.resources.requests.memory"
			p, err := New(s)
			Expect(p).To(Not(BeNil()))
			Expect(err).ToNot(HaveOccurred())

			results, err := p.Find(vmCirros)
			Expect(err).ToNot(HaveOccurred())
			Expect(results.Len()).To(BeNumerically(">=", 1))

			vals, err := results.AsInt64()
			Expect(err).ToNot(HaveOccurred())
			Expect(vals).To(HaveLen(1))
			Expect(vals[0]).To(BeNumerically(">", 1024))
		})

		It("Should provide integer result for quantity pointer object", func() {
			s := "jsonpath::.spec.domain.memory.guest"
			p, err := New(s)
			Expect(p).To(Not(BeNil()))
			Expect(err).ToNot(HaveOccurred())

			results, err := p.Find(vmCirros)
			Expect(err).ToNot(HaveOccurred())
			Expect(results.Len()).To(BeNumerically(">=", 1))

			vals, err := results.AsInt64()
			Expect(err).ToNot(HaveOccurred())
			Expect(vals).To(HaveLen(1))
			Expect(vals[0]).To(BeNumerically(">", 2147483647), "value is lower than 2Gi")
		})

		DescribeTable("Should provide integer result for quantity with a fraction", func(memory string, expected int64) {
			vmCirros.Spec.Template.Spec.Domain.Memory.Guest = ptr.To(resource.MustParse(memory))

			p, err := New("jsonpath::.spec.domain.memory.guest")
			Expect(err).ToNot(HaveOccurred())

			results, err := p.Find(vmCirros)
			Expect(err).ToNot(HaveOccurred())

			vals, err := results.AsInt64()
			Expect(err).ToNot(HaveOccurred())
			Expect(vals).To(ConsistOf(expected))
		},
			Entry("fraction of a byte, rounded up", "1.1Gi", int64(1181116007)),
			Entry("whole number of bytes", "1.5Gi", int64(1610612736)),
		)

		It("Should provide no integer results when quantity is not set", func() {
			vmCirros.Spec.Template.Spec.Domain.Memory = &kubevirtv1.Memory{Hugepages: &kubevirtv1.Hugepages{PageSize: "2Mi"}}

			p, err := New("jsonpath::.spec.domain.memory.guest")
			Expect(err).ToNot(HaveOccurred())

			results, err := p.Find(vmCirros)
			Expect(err).ToNot(HaveOccurred())

			vals, err := results.AsInt64()
			Expect(err).ToNot(HaveOccurred())
			Expect(vals).To(BeEmpty())
		})

		It("Should return error when integer is read as string", func() {
			p, err := New("jsonpath::.spec.domain.cpu.cores")
			Expect(err).ToNot(HaveOccurred())

			vmCirros.Spec.Template.Spec.Domain.CPU = &kubevirtv1.CPU{Cores: 2}
			results, err := p.Find(vmCirros)
			Expect(err).ToNot(HaveOccurred())

			_, err = results.AsString()
			Expect(err).To(MatchError(ContainSubstring("not string")))
		})

		It("Should provide some string results", func() {
			s := "jsonpath::.spec.domain.machine.type"
			p, err := New(s)
			Expect(p).To(Not(BeNil()))
			Expect(err).ToNot(HaveOccurred())

			results, err := p.Find(vmCirros)
			Expect(err).ToNot(HaveOccurred())
			Expect(results.Len()).To(BeNumerically(">=", 1))

			vals, err := results.AsString()
			Expect(err).ToNot(HaveOccurred())
			Expect(vals).To(HaveLen(1))
			Expect(vals[0]).To(Equal("q35"))
		})

		/* FIXME: the jsonpath package we use can't let us distinguish between:
		   - bogus paths (e.g. paths which don't make sense in a VM object) and
		   - uninitialized paths (e.g. legal paths but with a nil along the chain)
		It("Should handle uninitialized paths", func() {
			s := "jsonpath::.spec.domain.cpu.cores"
			p, err := New(s)
			Expect(p).To(Not(BeNil()))
			Expect(err).To(BeNil())

			err = p.Find(vmCirros)
			Expect(err).To(BeNil())
			Expect(p.Len()).To(BeNumerically("=", 0))
		})
		*/
	})
})
