package ir

// SupportsSeek reports whether an ordering position can use the typed seek codec.
func (typ LogicalTypeIR) SupportsSeek() bool {
	switch typ.Kind {
	case TypeBool, TypeInt16, TypeInt32, TypeInt64, TypeFloat32, TypeFloat64,
		TypeDecimal, TypeString, TypeUUID, TypeDate, TypeTime, TypeDateTime, TypeEnum:
		return true
	default:
		return false
	}
}
