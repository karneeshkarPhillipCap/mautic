package php

// Expr is a parsed PHP expression. Every node keeps its source text.
type Expr interface {
	Source() string
	Line() int
}

type node struct {
	Src string
	Ln  int
}

func (n node) Source() string { return n.Src }
func (n node) Line() int      { return n.Ln }

type (
	// Lit is a scalar literal: nil, bool, int64, float64 or string.
	Lit struct {
		node
		Val any
		// Interp is true for a string with variable interpolation.
		Interp bool
	}
	ArrayItem struct {
		Key    Expr // nil for an auto key
		Val    Expr
		Spread bool
		ByRef  bool
	}
	ArrayLit struct {
		node
		Items []ArrayItem
	}
	// Name is a bare name: a constant (FOO, true) or a function name.
	// Resolved is the namespace-resolved form.
	Name struct {
		node
		Name     string
		Resolved string
	}
	Var struct {
		node
		Name string // without "$"
	}
	// ClassConst is X::NAME. Name "class" means X::class.
	ClassConst struct {
		node
		Class     string // resolved class name; "self", "static", "parent" are resolved by the caller context
		ClassExpr Expr   // when the class part is an expression ($x::class)
		Name      string
	}
	StaticProp struct {
		node
		Class string
		Name  string
	}
	Arg struct {
		Name   string // named argument, or ""
		Val    Expr
		Spread bool
	}
	New struct {
		node
		Class string // resolved; "" for an anonymous class or a dynamic class
		Args  []Arg
	}
	// Call is f(...), X::m(...), $o->m(...) or $o?->m(...).
	// FirstClass is true for the first-class callable syntax f(...).
	Call struct {
		node
		Func       string // function name (resolved) for a plain call
		Class      string // class for a static call
		Obj        Expr   // object for a method call
		Callee     Expr   // callee expression for a dynamic call
		Method     string
		Args       []Arg
		FirstClass bool
	}
	Prop struct {
		node
		Obj  Expr
		Name string
	}
	Index struct {
		node
		X   Expr
		Key Expr // nil for []
	}
	Binary struct {
		node
		Op   string
		L, R Expr
	}
	Unary struct {
		node
		Op string
		X  Expr
	}
	Ternary struct {
		node
		Cond, Then, Else Expr // Then is nil for ?:
	}
	Assign struct {
		node
		Op     string
		Target Expr
		Val    Expr
	}
	Cast struct {
		node
		Type string
		X    Expr
	}
	// Closure is a function, fn or static closure. Body is kept as text.
	Closure struct {
		node
		Arrow  bool
		Params []Param
		// BodyStart and BodyEnd are token indexes of the body (for function: inside the braces).
		BodyStart, BodyEnd int
	}
	Match struct {
		node
	}
	// Raw is any expression the parser does not model.
	Raw struct {
		node
	}
)

// Attribute is one #[Name(args)] entry.
type Attribute struct {
	Name  string // resolved class name
	Short string // last segment
	Args  []Arg
	Line  int
	Src   string
}

// Arg returns the named argument, or the positional argument at index pos.
func (a *Attribute) Arg(name string, pos int) Expr { return FindArg(a.Args, name, pos) }

// FindArg returns the named argument, or the positional argument at index pos.
// Pass pos -1 to look only for the named one.
func FindArg(args []Arg, name string, pos int) Expr {
	for _, ar := range args {
		if ar.Name != "" && ar.Name == name {
			return ar.Val
		}
	}
	if pos < 0 {
		return nil
	}
	i := 0
	for _, ar := range args {
		if ar.Name != "" {
			break
		}
		if i == pos {
			return ar.Val
		}
		i++
	}
	return nil
}

type Param struct {
	Name     string
	Type     string
	Default  Expr
	Attrs    []Attribute
	Promoted string // visibility when promoted
	Variadic bool
	ByRef    bool
}

type ClassConstDecl struct {
	Name  string
	Expr  Expr
	Attrs []Attribute
	Line  int
	Case  bool // enum case
}

type Property struct {
	Name     string
	Type     string
	Default  Expr
	Attrs    []Attribute
	Static   bool
	Promoted bool
	Line     int
	Doc      string
}

type Method struct {
	Name       string
	Visibility string
	Static     bool
	Abstract   bool
	Attrs      []Attribute
	Params     []Param
	ReturnType string
	// BodyStart and BodyEnd are token indexes inside the braces. Both are 0 for an abstract method.
	BodyStart, BodyEnd int
	Line               int
	Doc                string
}

type Class struct {
	Kind       string // class, interface, trait, enum
	Name       string
	FQCN       string
	Abstract   bool
	Final      bool
	Extends    []string // resolved; classes have at most one
	Implements []string
	Traits     []string
	Attrs      []Attribute
	Consts     []ClassConstDecl
	Props      []Property
	Methods    []Method
	Line       int
	Doc        string
	File       *File
}

func (c *Class) Method(name string) *Method {
	for i := range c.Methods {
		if equalFold(c.Methods[i].Name, name) {
			return &c.Methods[i]
		}
	}
	return nil
}

func (c *Class) Parent() string {
	if c.Kind != "interface" && len(c.Extends) > 0 {
		return c.Extends[0]
	}
	return ""
}

type File struct {
	Path      string
	Src       string
	Toks      []Token
	Comments  []Comment
	Namespace string
	Uses      map[string]string // alias (lowercase) -> FQCN, for classes
	UseList   []string          // every class FQCN imported, in order
	FuncUses  map[string]string
	ConstUses map[string]string
	Classes   []*Class
	Return    Expr // the first top-level "return" expression
	Errors    []string
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 32
		}
		if y >= 'A' && y <= 'Z' {
			y += 32
		}
		if x != y {
			return false
		}
	}
	return true
}
