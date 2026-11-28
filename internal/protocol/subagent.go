package protocol

const (
	MinSubagentCPU       = 0.01
	MaxSubagentCPU       = 2
	MinSubagentMemoryMiB = 6
	MaxSubagentMemoryMiB = 2048
	MaxSubagentWaitSec   = 20
)

type SubagentResources struct {
	CPU       float64 `json:"cpu"`
	MemoryMiB int     `json:"memory_mib"`
}

func (r SubagentResources) Valid() bool {
	return r.CPU >= MinSubagentCPU && r.CPU <= MaxSubagentCPU &&
		r.MemoryMiB >= MinSubagentMemoryMiB && r.MemoryMiB <= MaxSubagentMemoryMiB
}

type SubagentAssignment struct {
	Title  string `json:"title"`
	Prompt string `json:"prompt"`
	SubagentResources
}
