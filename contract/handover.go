package contract

// Handover is the body of a reach admission, naming the host an operator is about to call and, under Outputs, each value its provider made while the operation runs, keyed by the output name the block declares.
type Handover struct {
	Host    string            `json:"host"`
	Port    int               `json:"port"`
	Outputs map[string]string `json:"outputs,omitempty"`
}
