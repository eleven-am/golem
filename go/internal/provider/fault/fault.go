package fault

type Kind uint8

const (
	None Kind = iota
	UniqueCollision
	Interference
	// Unavailable means the database cannot be reached right now, for example
	// a refused connection or a server that is shutting down. It is not
	// interference between concurrent work, so transaction and upsert retry do
	// not treat it as such.
	Unavailable
)

type Classifier interface{ ClassifyProviderFault(error) Kind }
