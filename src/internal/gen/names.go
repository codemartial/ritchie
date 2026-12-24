// This file constructs the Go identifiers of generated programs, which a kind
// prefix and escaped parts keep distinct for distinct Ritchie names.
package gen

import "strings"

// esc returns one part of a Ritchie name as a Go identifier fragment, in which "_d" does not occur.
func esc(part string) string {
	var b strings.Builder
	for _, c := range part {
		switch c {
		case '_':
			b.WriteString("_u")
		case '!':
			b.WriteString("_x")
		case '@':
			b.WriteString("_s")
		case '$':
			b.WriteString("_e")
		case '%':
			b.WriteString("_q")
		case '~':
			b.WriteString("_t")
		case '>':
			b.WriteString("_g")
		case '#':
			b.WriteString("_h")
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// typeName is the Go name of a declared struct, enum, or service type, or of the payload struct of an error type.
func typeName(module, name string) string {
	if strings.HasSuffix(name, "!") {
		return "P_d" + esc(module) + "_d" + esc(name)
	}
	return "T_d" + esc(module) + "_d" + esc(name)
}

// freeName is the Go name of a free function.
func freeName(module, name string) string { return "F_d" + esc(module) + "_d" + esc(name) }

// methodName is the Go name of a method of an owner type.
func methodName(module, owner, name string) string {
	return "M_d" + esc(module) + "_d" + esc(owner) + "_d" + esc(name)
}

// memberName is the Go name of the constant of an enum member.
func memberName(module, enum, member string) string {
	return "N_d" + esc(module) + "_d" + esc(enum) + "_d" + esc(member)
}

// constName is the Go name of the variable of a module constant.
func constName(module, name string) string { return "C_d" + esc(module) + "_d" + esc(name) }

// decoderName is the Go name of the JSON decoder of a struct type that the code of a home module uses.
func decoderName(home, module, name string) string {
	return "D_d" + esc(home) + "_d" + esc(module) + "_d" + esc(name)
}

// helperName is the Go name of a function of a kind over a struct type that a home module holds.
func helperName(kind, home, module, name string) string {
	return kind + "_d" + esc(home) + "_d" + esc(module) + "_d" + esc(name)
}

// errorName is the Go name of the constant of the registered identifier of a declared error type.
func errorName(module, name string) string { return "X_d" + esc(module) + "_d" + esc(name) }

// locationsName is the Go name of the variable of the identifier of the first location of a module.
func locationsName(module string) string { return "B_d" + esc(module) + "_d" }

// markName is the Go name of the constant that every importer of the package of a module uses.
func markName(module string) string { return "Z_d" + esc(module) + "_d" }

// unitName is the Go name of the function that returns the specification of a unit.
func unitName(module, unit string) string {
	return "U_d" + esc(module) + "_d" + strings.ReplaceAll(esc(unit), ".", "_d")
}

// entityName is the Go name of the variable that holds the entity type of an entity over the store.
func entityName(module, name string) string { return "E_d" + esc(module) + "_d" + esc(name) }

// streamName is the Go name of the variable that holds a stream over the event log.
func streamName(module, name string) string { return "L_d" + esc(module) + "_d" + esc(name) }

// identifiersName is the Go name of the function that returns the identifiers of the instances of an entity.
func identifiersName(module, name string) string { return "I_d" + esc(module) + "_d" + esc(name) }

// readerName is the Go name of the function that executes a method of an entity that only reads.
func readerName(module, owner, name string) string {
	return "R_d" + esc(module) + "_d" + esc(owner) + "_d" + esc(name)
}

// queryName is the Go name of the variable that holds the unit of a query.
func queryName(module, owner, name string) string {
	return "Q_d" + esc(module) + "_d" + esc(owner) + "_d" + esc(name)
}

// localName is the Go name of a local variable, parameter, or arm binding.
func localName(name string) string { return "v_" + esc(name) }

// fieldName is the Go name of a struct or payload field.
func fieldName(name string) string { return "V_" + esc(name) }
