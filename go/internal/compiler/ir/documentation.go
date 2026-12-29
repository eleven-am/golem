package ir

// Description records source documentation outside the executable contract.
type Description struct {
	Type      string
	Field     string
	Argument  string
	Extension ExtensionID
	GoName    string
	Text      string
	Span      SourceSpan
}
