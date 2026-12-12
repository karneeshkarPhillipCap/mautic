package extract

import (
	"sort"
	"strings"

	"mauticinventory/internal/php"
	"mauticinventory/internal/repo"
)

type EntityField struct {
	Property string `json:"property"`
	Column   string `json:"column"`
	// ImplicitColumn is true when #[ORM\Column] has no name. Doctrine's DefaultNamingStrategy then uses the property name as is.
	ImplicitColumn bool     `json:"implicit_column,omitempty"`
	Type           string   `json:"type"`
	PHPArray       bool     `json:"php_serialized_array,omitempty"` // DBAL type 'array': PHP serialize() in a LONGTEXT column
	Length         any      `json:"length,omitempty"`
	Precision      any      `json:"precision,omitempty"`
	Scale          any      `json:"scale,omitempty"`
	Nullable       bool     `json:"nullable,omitempty"`
	Unique         bool     `json:"unique,omitempty"`
	ID             bool     `json:"id,omitempty"`
	Generated      string   `json:"generated_value,omitempty"`
	Options        any      `json:"options,omitempty"`
	EnumType       string   `json:"enum_type,omitempty"`
	PHPType        string   `json:"php_type,omitempty"`
	DeclaredIn     string   `json:"declared_in,omitempty"` // parent class or trait, when not the entity itself
	Extra          []string `json:"extra,omitempty"`
}

type JoinColumn struct {
	Name                 string `json:"name"`
	Implicit             bool   `json:"implicit,omitempty"`
	ReferencedColumnName string `json:"referenced_column"`
	Nullable             *bool  `json:"nullable,omitempty"`
	OnDelete             string `json:"on_delete,omitempty"`
	Unique               bool   `json:"unique,omitempty"`
}

type EntityAssoc struct {
	Property     string       `json:"property"`
	Kind         string       `json:"kind"` // ManyToOne, OneToMany, ManyToMany, OneToOne
	Target       string       `json:"target"`
	MappedBy     string       `json:"mapped_by,omitempty"`
	InversedBy   string       `json:"inversed_by,omitempty"`
	Owning       bool         `json:"owning"`
	Cascade      []string     `json:"cascade,omitempty"`
	Fetch        string       `json:"fetch,omitempty"`
	OrphanRemove bool         `json:"orphan_removal,omitempty"`
	IndexBy      string       `json:"index_by,omitempty"`
	OrderBy      any          `json:"order_by,omitempty"`
	ID           bool         `json:"id,omitempty"`
	JoinColumns  []JoinColumn `json:"join_columns,omitempty"`
	JoinTable    string       `json:"join_table,omitempty"`
	InverseJoin  []JoinColumn `json:"inverse_join_columns,omitempty"`
	Overridden   bool         `json:"overridden,omitempty"`
	DeclaredIn   string       `json:"declared_in,omitempty"`
}

type EntityIndex struct {
	Name    string   `json:"name,omitempty"`
	Unique  bool     `json:"unique,omitempty"`
	Columns []string `json:"columns,omitempty"`
	Fields  []string `json:"fields,omitempty"`
	Flags   []string `json:"flags,omitempty"`
	Options any      `json:"options,omitempty"`
}

type Entity struct {
	Class          string              `json:"class"`
	Table          string              `json:"table"`
	TableImplicit  bool                `json:"table_implicit,omitempty"`
	Repository     string              `json:"repository,omitempty"`
	ReadOnly       bool                `json:"read_only,omitempty"`
	Parent         string              `json:"parent,omitempty"`
	MappedParents  []string            `json:"mapped_superclasses,omitempty"`
	Traits         []string            `json:"mapping_traits,omitempty"`
	ChangeTracking string              `json:"change_tracking,omitempty"`
	Lifecycle      map[string][]string `json:"lifecycle_callbacks,omitempty"`
	Fields         []EntityField       `json:"fields"`
	Associations   []EntityAssoc       `json:"associations"`
	Indexes        []EntityIndex       `json:"indexes"`
	CompositeID    bool                `json:"composite_id,omitempty"`
	HasArrayType   bool                `json:"has_array_type,omitempty"`
	APIResource    bool                `json:"api_platform_resource,omitempty"`
	Bundle         string              `json:"bundle"`
	Source         Source              `json:"source"`
}

const ormNS = "Doctrine\\ORM\\Mapping\\"

func ormAttrs(attrs []php.Attribute, short string) []php.Attribute {
	return findAttrs(attrs, ormNS+short)
}

// Entities reads the Doctrine attribute mapping. Mautic's AttributeAndStaticPhpDriver also reads a static
// loadMetadata(); no entity in the repo has one now, and the extractor reports a gap if one appears.
func Entities(r *repo.Repo) *Result {
	res := &Result{Kind: "entities"}
	var items []Entity
	arrayCols := 0
	for _, c := range prodClasses(r) {
		ea := ormAttrs(c.Attrs, "Entity")
		if len(ea) == 0 {
			if c.Kind == "class" && c.Method("loadMetadata") != nil && c.Method("loadMetadata").Static {
				res.Gaps = append(res.Gaps, Gap{"entities", classSource(c), "static loadMetadata() mapping is not read"})
			}
			continue
		}
		ctx := repo.Ctx{File: c.File, Class: c}
		e := Entity{Class: c.FQCN, Parent: c.Parent(), Bundle: bundleOf(r, c.File.Path), Source: classSource(c)}
		if v, ok := r.ArgVal(ea[0].Args, "repositoryClass", 0, ctx); ok {
			e.Repository = repo.StrOr(v)
		}
		if v, ok := r.ArgVal(ea[0].Args, "readOnly", 1, ctx); ok && v == true {
			e.ReadOnly = true
		}
		if m := c.Method("loadMetadata"); m != nil && m.Static {
			res.Gaps = append(res.Gaps, Gap{"entities", classSource(c), "entity also has static loadMetadata(); that part is not read"})
		}
		e.APIResource = len(findAttrs(c.Attrs, "ApiPlatform\\Metadata\\ApiResource")) > 0
		if ta := ormAttrs(c.Attrs, "Table"); len(ta) > 0 {
			v, _ := r.ArgVal(ta[0].Args, "name", 0, ctx)
			e.Table = repo.StrOr(v)
			for _, k := range []string{"indexes", "uniqueConstraints"} {
				if v, ok := r.ArgVal(ta[0].Args, k, -1, ctx); ok {
					res.Gaps = append(res.Gaps, Gap{"entities", classSource(c), "Table(" + k + ": ...) is not read: " + repo.StrOr(v)})
				}
			}
		}
		if e.Table == "" {
			e.Table = c.Name // DefaultNamingStrategy::classToTableName
			e.TableImplicit = true
		}
		if a := ormAttrs(c.Attrs, "ChangeTrackingPolicy"); len(a) > 0 {
			v, _ := r.ArgVal(a[0].Args, "value", 0, ctx)
			e.ChangeTracking = repo.StrOr(v)
		}
		for _, a := range c.Attrs {
			if a.Name != ormNS+"Index" && a.Name != ormNS+"UniqueConstraint" {
				continue
			}
			ix := EntityIndex{Unique: a.Short == "UniqueConstraint"}
			if v, ok := r.ArgVal(a.Args, "name", 0, ctx); ok {
				ix.Name = repo.StrOr(v)
			}
			if v, ok := r.ArgVal(a.Args, "columns", 1, ctx); ok {
				ix.Columns = repo.Strings(v)
			}
			if v, ok := r.ArgVal(a.Args, "fields", 2, ctx); ok {
				ix.Fields = repo.Strings(v)
			}
			if v, ok := r.ArgVal(a.Args, "flags", 3, ctx); ok {
				ix.Flags = repo.Strings(v)
			}
			if v, ok := r.ArgVal(a.Args, "options", 4, ctx); ok {
				ix.Options = v
			}
			e.Indexes = append(e.Indexes, ix)
		}

		// Mapping sources: mapped superclasses (top first), then the entity, each with its traits.
		var chain []*php.Class
		anc := r.Ancestors(c)
		for i := len(anc) - 1; i >= 1; i-- {
			if len(ormAttrs(anc[i].Attrs, "MappedSuperclass")) > 0 {
				chain = append(chain, anc[i])
				e.MappedParents = append(e.MappedParents, anc[i].FQCN)
			}
		}
		chain = append(chain, c)
		e.Lifecycle = map[string][]string{}
		seenProp := map[string]int{}
		for _, owner := range chain {
			srcs := append([]*php.Class{owner}, r.TraitsDeep(owner)...)
			for _, src := range srcs {
				declared := ""
				if src != c {
					declared = src.FQCN
				}
				sctx := repo.Ctx{File: src.File, Class: c}
				mapped := false
				for _, p := range src.Props {
					f, as, ok := entityProp(r, p, sctx)
					if !ok {
						continue
					}
					mapped = true
					if f != nil {
						f.DeclaredIn = declared
						if f.PHPArray {
							e.HasArrayType = true
							arrayCols++
						}
						if k, dup := seenProp["f:"+f.Property]; dup {
							e.Fields[k] = *f
						} else {
							seenProp["f:"+f.Property] = len(e.Fields)
							e.Fields = append(e.Fields, *f)
						}
					}
					if as != nil {
						as.DeclaredIn = declared
						if k, dup := seenProp["a:"+as.Property]; dup {
							e.Associations[k] = *as
						} else {
							seenProp["a:"+as.Property] = len(e.Associations)
							e.Associations = append(e.Associations, *as)
						}
					}
				}
				if mapped && src.Kind == "trait" {
					e.Traits = append(e.Traits, src.FQCN)
				}
				for _, m := range src.Methods {
					for _, a := range m.Attrs {
						switch a.Name {
						case ormNS + "PrePersist", ormNS + "PostPersist", ormNS + "PreUpdate", ormNS + "PostUpdate",
							ormNS + "PreRemove", ormNS + "PostRemove", ormNS + "PostLoad", ormNS + "PreFlush":
							ev := strings.ToLower(a.Short[:1]) + a.Short[1:]
							e.Lifecycle[ev] = append(e.Lifecycle[ev], m.Name)
						}
					}
				}
			}
		}
		if len(e.Lifecycle) > 0 && len(ormAttrs(c.Attrs, "HasLifecycleCallbacks")) == 0 {
			res.Gaps = append(res.Gaps, Gap{"entities", classSource(c), "lifecycle callback attributes without #[ORM\\HasLifecycleCallbacks] on the entity; Doctrine may ignore them"})
		}
		if len(e.Lifecycle) == 0 {
			e.Lifecycle = nil
		}
		// AssociationOverrides
		for _, a := range ormAttrs(c.Attrs, "AssociationOverrides") {
			list, _ := php.FindArg(a.Args, "overrides", 0).(*php.ArrayLit)
			if list == nil {
				continue
			}
			for _, it := range list.Items {
				n, ok := it.Val.(*php.New)
				if !ok {
					continue
				}
				name := repo.StrOr(r.Eval(php.FindArg(n.Args, "name", 0), ctx))
				for i := range e.Associations {
					as := &e.Associations[i]
					if as.Property != name {
						continue
					}
					as.Overridden = true
					if v := php.FindArg(n.Args, "joinColumns", 1); v != nil {
						as.JoinColumns = joinCols(r, v, ctx, as.Property)
					}
					if v := php.FindArg(n.Args, "inverseJoinColumns", 2); v != nil {
						as.InverseJoin = joinCols(r, v, ctx, "")
					}
					if v, ok := php.FindArg(n.Args, "joinTable", 3).(*php.New); ok {
						as.JoinTable = repo.StrOr(r.Eval(php.FindArg(v.Args, "name", 0), ctx))
					}
					if v, ok := r.ArgVal(n.Args, "inversedBy", 4, ctx); ok {
						as.InversedBy = repo.StrOr(v)
					}
					if v, ok := r.ArgVal(n.Args, "fetch", 5, ctx); ok {
						as.Fetch = repo.StrOr(v)
					}
				}
			}
		}
		// Defaults for owning ManyToMany without a join table.
		ids := 0
		for _, f := range e.Fields {
			if f.ID {
				ids++
			}
		}
		for i := range e.Associations {
			as := &e.Associations[i]
			if as.ID {
				ids++
			}
			if as.Kind == "ManyToMany" && as.Owning && as.JoinTable == "" {
				as.JoinTable = strings.ToLower(c.Name + "_" + shortName(as.Target))
				res.Gaps = append(res.Gaps, Gap{"entities", classSource(c), "ManyToMany " + as.Property + " has no join table name; the default name is assumed"})
			}
		}
		e.CompositeID = ids > 1
		if e.Fields == nil {
			e.Fields = []EntityField{}
		}
		if e.Associations == nil {
			e.Associations = []EntityAssoc{}
		}
		if e.Indexes == nil {
			e.Indexes = []EntityIndex{}
		}
		items = append(items, e)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Table < items[j].Table })
	res.Items = items
	res.Count = len(items)
	res.PerBundle = countBy(items, func(e Entity) string { return e.Bundle })
	res.Gaps = append(res.Gaps,
		Gap{"entities", Source{File: "app/bundles/LeadBundle/Entity/LeadField.php"}, "custom contact and company fields are added at run time as columns of leads and companies (LeadBundle Field\\SchemaDefinition and ColumnSchemaHelper); they are not in the static mapping"},
		Gap{"entities", Source{File: "app/bundles/CoreBundle/EventListener/DoctrineEventsSubscriber.php"}, "table names get the mautic.db_table_prefix parameter at run time; the names here have no prefix"},
		Gap{"entities", Source{File: "app/migrations"}, "Doctrine migrations and raw SQL tables outside the ORM are not listed"},
	)
	types := map[string]int{}
	for _, e := range items {
		for _, f := range e.Fields {
			types[f.Type]++
		}
	}
	res.Extra = map[string]any{"column_types": types, "array_type_columns": arrayCols}
	return res
}

func joinCols(r *repo.Repo, e php.Expr, ctx repo.Ctx, prop string) []JoinColumn {
	var out []JoinColumn
	add := func(n *php.New) {
		jc := JoinColumn{ReferencedColumnName: "id"}
		if v, ok := r.ArgVal(n.Args, "name", 0, ctx); ok && v != nil {
			jc.Name = repo.StrOr(v)
		} else if prop != "" {
			jc.Name = prop + "_id"
			jc.Implicit = true
		}
		if v, ok := r.ArgVal(n.Args, "referencedColumnName", 1, ctx); ok {
			jc.ReferencedColumnName = repo.StrOr(v)
		}
		if v, ok := r.ArgVal(n.Args, "nullable", -1, ctx); ok {
			b, _ := v.(bool)
			jc.Nullable = &b
		}
		if v, ok := r.ArgVal(n.Args, "onDelete", -1, ctx); ok {
			jc.OnDelete = repo.StrOr(v)
		}
		if v, ok := r.ArgVal(n.Args, "unique", -1, ctx); ok && v == true {
			jc.Unique = true
		}
		out = append(out, jc)
	}
	switch x := e.(type) {
	case *php.New:
		add(x)
	case *php.ArrayLit:
		for _, it := range x.Items {
			if n, ok := it.Val.(*php.New); ok {
				add(n)
			}
		}
	}
	return out
}

func joinColFromAttr(r *repo.Repo, a php.Attribute, ctx repo.Ctx, prop string) JoinColumn {
	n := &php.New{Class: a.Name, Args: a.Args}
	return joinCols(r, n, ctx, prop)[0]
}

// entityProp reads the ORM attributes of one property.
func entityProp(r *repo.Repo, p php.Property, ctx repo.Ctx) (*EntityField, *EntityAssoc, bool) {
	isID := len(ormAttrs(p.Attrs, "Id")) > 0
	if ca := ormAttrs(p.Attrs, "Column"); len(ca) > 0 {
		a := ca[0]
		f := &EntityField{Property: p.Name, ID: isID, PHPType: p.Type, Type: "string"}
		if v, ok := r.ArgVal(a.Args, "name", 0, ctx); ok && v != nil {
			f.Column = repo.StrOr(v)
		} else {
			f.Column = p.Name
			f.ImplicitColumn = true
		}
		if v, ok := r.ArgVal(a.Args, "type", 1, ctx); ok {
			f.Type = repo.StrOr(v)
		} else {
			f.Extra = append(f.Extra, "type not set; Doctrine infers it from the PHP type")
			f.Type = "(inferred:" + p.Type + ")"
		}
		f.PHPArray = f.Type == "array"
		if v, ok := r.ArgVal(a.Args, "length", 2, ctx); ok {
			f.Length = v
		}
		if v, ok := r.ArgVal(a.Args, "precision", 3, ctx); ok {
			f.Precision = v
		}
		if v, ok := r.ArgVal(a.Args, "scale", 4, ctx); ok {
			f.Scale = v
		}
		if v, ok := r.ArgVal(a.Args, "unique", 5, ctx); ok && v == true {
			f.Unique = true
		}
		if v, ok := r.ArgVal(a.Args, "nullable", 6, ctx); ok && v == true {
			f.Nullable = true
		}
		if v, ok := r.ArgVal(a.Args, "options", 10, ctx); ok {
			f.Options = v
		}
		if v, ok := r.ArgVal(a.Args, "enumType", 9, ctx); ok {
			f.EnumType = repo.StrOr(v)
		}
		for _, k := range []string{"columnDefinition", "insertable", "updatable", "generated"} {
			if v, ok := r.ArgVal(a.Args, k, -1, ctx); ok {
				f.Extra = append(f.Extra, k+"="+repo.StrOr(v))
			}
		}
		if g := ormAttrs(p.Attrs, "GeneratedValue"); len(g) > 0 {
			f.Generated = "AUTO"
			if v, ok := r.ArgVal(g[0].Args, "strategy", 0, ctx); ok {
				f.Generated = repo.StrOr(v)
			}
		}
		return f, nil, true
	}
	for _, kind := range []string{"ManyToOne", "OneToMany", "ManyToMany", "OneToOne"} {
		aa := ormAttrs(p.Attrs, kind)
		if len(aa) == 0 {
			continue
		}
		a := aa[0]
		as := &EntityAssoc{Property: p.Name, Kind: kind, ID: isID}
		// Positional parameter order of the Doctrine ORM 3 attribute constructors.
		pos := func(oneToOne, manyToOne, oneToMany, manyToMany int) int {
			switch kind {
			case "OneToOne":
				return oneToOne
			case "ManyToOne":
				return manyToOne
			case "OneToMany":
				return oneToMany
			}
			return manyToMany
		}
		if v, ok := r.ArgVal(a.Args, "targetEntity", pos(0, 0, 1, 0), ctx); ok {
			as.Target = repo.StrOr(v)
		}
		if v, ok := r.ArgVal(a.Args, "mappedBy", pos(1, -1, 0, 1), ctx); ok {
			as.MappedBy = repo.StrOr(v)
		}
		if v, ok := r.ArgVal(a.Args, "inversedBy", pos(2, 3, -1, 2), ctx); ok {
			as.InversedBy = repo.StrOr(v)
		}
		if v, ok := r.ArgVal(a.Args, "cascade", -1, ctx); ok {
			as.Cascade = repo.Strings(v)
		}
		if v, ok := r.ArgVal(a.Args, "fetch", -1, ctx); ok {
			as.Fetch = repo.StrOr(v)
		}
		if v, ok := r.ArgVal(a.Args, "orphanRemoval", -1, ctx); ok && v == true {
			as.OrphanRemove = true
		}
		if v, ok := r.ArgVal(a.Args, "indexBy", -1, ctx); ok {
			as.IndexBy = repo.StrOr(v)
		}
		as.Owning = as.MappedBy == "" && kind != "OneToMany"
		if ob := ormAttrs(p.Attrs, "OrderBy"); len(ob) > 0 {
			as.OrderBy, _ = r.ArgVal(ob[0].Args, "value", 0, ctx)
		}
		for _, jc := range ormAttrs(p.Attrs, "JoinColumn") {
			as.JoinColumns = append(as.JoinColumns, joinColFromAttr(r, jc, ctx, p.Name))
		}
		if as.Owning && (kind == "ManyToOne" || kind == "OneToOne") && len(as.JoinColumns) == 0 {
			as.JoinColumns = []JoinColumn{{Name: p.Name + "_id", Implicit: true, ReferencedColumnName: "id"}}
		}
		if jt := ormAttrs(p.Attrs, "JoinTable"); len(jt) > 0 {
			v, _ := r.ArgVal(jt[0].Args, "name", 0, ctx)
			as.JoinTable = repo.StrOr(v)
			if v := php.FindArg(jt[0].Args, "joinColumns", -1); v != nil {
				as.JoinColumns = joinCols(r, v, ctx, "")
			}
			if v := php.FindArg(jt[0].Args, "inverseJoinColumns", -1); v != nil {
				as.InverseJoin = joinCols(r, v, ctx, "")
			}
		}
		for _, jc := range ormAttrs(p.Attrs, "InverseJoinColumn") {
			as.InverseJoin = append(as.InverseJoin, joinColFromAttr(r, jc, ctx, ""))
		}
		return nil, as, true
	}
	return nil, nil, false
}
