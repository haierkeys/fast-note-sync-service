package dto

type StructureCommitRequest struct {
	Vault          string `json:"vault"`
	Path           string `json:"path"`
	OldPath        string `json:"oldPath"`
	BaseHash       string `json:"baseHash"`
	TargetBaseHash string `json:"targetBaseHash,omitempty"`
	Context        string `json:"context"`
	ClientOpID     string `json:"clientOpId"`
}
