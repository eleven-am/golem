package fault

type Kind uint8

const (
	None Kind = iota
	UniqueCollision
	Interference
)

type Classifier interface{ ClassifyProviderFault(error) Kind }
