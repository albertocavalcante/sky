package linter

// Policy is a rule that a project states as data, so that no code of the project
// runs. It bans a call or a load, or requires arguments of a call.
type Policy struct {
	// ID is the rule name, as namespace/name.
	ID string
	// Message tells the reader what to do instead. It is optional for a
	// required argument.
	Message string
	// Call matches the written name of a called function, such as "genrule",
	// "native.*" or "*_test".
	Call string
	// AllowLoaded exempts the calls of a name that a load binds from a ban.
	AllowLoaded bool
	// Load is the module string of a banned load, as written.
	Load string
	// Symbols limits a banned load to these names of the module.
	Symbols []string
	// Args are the keyword arguments that each matching call must have.
	Args []string
	// Severity replaces the default, a warning, if HasSeverity is set.
	Severity    Severity
	HasSeverity bool
}

// CheckCategory is the category of every rule made from a check.
const CheckCategory = "check"

// Check declares a rule that a function of a Starlark file of the project
// implements. Running it runs that code.
type Check struct {
	// ID is the rule name, as namespace/name.
	ID string
	// File is the module of the function, relative to the directory of the
	// configuration, with slashes.
	File string
	// Function is the name of the function, which takes ctx and file.
	Function string
	// Doc describes the rule.
	Doc string
	// Severity replaces the default, a warning, if HasSeverity is set.
	Severity    Severity
	HasSeverity bool
}
