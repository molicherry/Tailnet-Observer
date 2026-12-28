// Package windowsupdate pins the release measured by the independent
// operator and installer. Neither measured Full inventory may import it.
package windowsupdate

// ADR-0117 is a single signed predecessor, independent of future targets.
// Never infer eligibility from a daemon version or an original file name.
const (
	RestoredFull     = "348dc9fc3af476ded5ad11b9ab72328cd76eedaa4dc32901c9d4fb5cc41d90c3"
	RestoredRecovery = "75516a7caa466f3592510b53514986b7c28a49c3732cfa4bcf0fec4245d43193"
	RestoredMark     = "Restored x64 predecessor: " + RestoredFull + "/" + RestoredRecovery
)

const (
	Full  = "348dc9fc3af476ded5ad11b9ab72328cd76eedaa4dc32901c9d4fb5cc41d90c3"
	Clean = "5b6e1514398fe877fc43604f8f873e6dbac57352da4c262e1cc6e1d38815b25c"
)
