package typemap

import (
	"go/types"
	"strings"
	"testing"
)

func TestIsStringUnion(t *testing.T) {
	cases := []struct {
		name string
		def  TypeDef
		want bool
	}{
		{"string union", TypeDef{Kind: TypeDefUnion, UnionMembers: []string{`"a"`, `"b"`}}, true},
		{"single string union", TypeDef{Kind: TypeDefUnion, UnionMembers: []string{`"only"`}}, true},
		{"numeric union", TypeDef{Kind: TypeDefUnion, UnionMembers: []string{"1", "2"}}, false},
		{"negative numeric union", TypeDef{Kind: TypeDefUnion, UnionMembers: []string{"-1", "0"}}, false},
		{"empty union", TypeDef{Kind: TypeDefUnion, UnionMembers: nil}, false},
		{"interface", TypeDef{Kind: TypeDefInterface}, false},
		{"alias", TypeDef{Kind: TypeDefAlias, Alias: Prim{Name: "string"}}, false},
		{"non-union with stray members", TypeDef{Kind: TypeDefInterface, UnionMembers: []string{`"a"`}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.def.IsStringUnion(); got != tc.want {
				t.Errorf("IsStringUnion() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCollectFieldsEmbeddedExtendsAndFlattening(t *testing.T) {
	m := NewMapper(nil)
	pkg := types.NewPackage("example.com/app", "app")

	baseFields := []*types.Var{
		types.NewField(0, pkg, "BaseID", types.Typ[types.String], false),
	}
	base := types.NewNamed(types.NewTypeName(0, pkg, "Base", nil), types.NewStruct(baseFields, []string{`json:"baseId"`}), nil)
	ext := types.NewNamed(types.NewTypeName(0, pkg, "Ext", nil), types.NewStruct([]*types.Var{
		types.NewField(0, pkg, "ExtID", types.Typ[types.String], false),
	}, []string{`json:"extId"`}), nil)

	st := types.NewStruct([]*types.Var{
		types.NewField(0, pkg, "Base", base, true),
		types.NewField(0, pkg, "Ext", types.NewPointer(ext), true),
		types.NewField(0, pkg, "Name", types.Typ[types.String], false),
	}, []string{
		``,
		`tstype:",extends"`,
		`json:"name" validate:"required,omitempty,unknown_rule=abc" ts_doc:"Display name" zod_omit:"true"`,
	})

	var fields []Field
	var extends []Extend
	m.collectFields(st, &fields, &extends, nil)

	if len(fields) != 2 {
		t.Fatalf("collectFields produced %d fields, want 2: %#v", len(fields), fields)
	}
	if fields[0].Name != "baseId" || Print(fields[0].Tree) != "string" {
		t.Errorf("flattened embedded field = %#v, want baseId string", fields[0])
	}
	name := fields[1]
	if name.Name != "name" || name.Optional || !name.ValidateOmitempty || name.Comment != "Display name" || !name.ZodOmit {
		t.Errorf("name field metadata = %#v", name)
	}
	if len(name.UnsupportedZod) != 1 || name.UnsupportedZod[0].Tag != "unknown_rule" {
		t.Errorf("unsupported rules = %#v", name.UnsupportedZod)
	}
	if len(extends) != 1 || Print(m.Resolve(extends[0])) != "Partial<Ext>" {
		t.Errorf("extends = %#v, want Partial<Ext>", extends)
	}
}

func TestUnionType(t *testing.T) {
	pkg := types.NewPackage("main", "main")
	statusObj := types.NewTypeName(0, pkg, "Status", nil)
	statusType := types.NewNamed(statusObj, types.Typ[types.String], nil)

	m := NewMapper(map[string]TypeMeta{
		TypeID(statusObj): {ConstValues: []string{`"active"`, `"pending"`}},
	})

	got := Print(m.Resolve(m.Tree(statusType)))
	if got != "Status" {
		t.Errorf("Resolve(Convert(Status)) = %q, want %q", got, "Status")
	}

	defs := m.Defs()
	if len(defs) != 1 {
		t.Fatalf("got %d defs, want 1", len(defs))
	}
	if defs[0].Kind != TypeDefUnion {
		t.Errorf("Kind = %v, want TypeDefUnion", defs[0].Kind)
	}
	if len(defs[0].UnionMembers) != 2 {
		t.Errorf("UnionMembers = %v, want 2 members", defs[0].UnionMembers)
	}
}

func TestUnionTypeDedup(t *testing.T) {
	pkg := types.NewPackage("main", "main")
	obj := types.NewTypeName(0, pkg, "Status", nil)
	named := types.NewNamed(obj, types.Typ[types.String], nil)

	m := NewMapper(map[string]TypeMeta{
		TypeID(obj): {ConstValues: []string{`"a"`, `"b"`}},
	})

	m.Tree(named)
	m.Tree(named)

	if len(m.Defs()) != 1 {
		t.Errorf("got %d defs after double Convert, want 1", len(m.Defs()))
	}
}

func TestAliasType(t *testing.T) {
	pkg := types.NewPackage("main", "main")
	obj := types.NewTypeName(0, pkg, "UserRole", nil)
	alias := types.NewAlias(obj, types.Typ[types.String])

	m := NewMapper(map[string]TypeMeta{
		TypeID(obj): {IsAlias: true},
	})

	got := Print(m.Resolve(m.Tree(alias)))
	if got != "UserRole" {
		t.Errorf("Resolve(Convert(UserRole)) = %q, want %q", got, "UserRole")
	}

	defs := m.Defs()
	if len(defs) != 1 {
		t.Fatalf("got %d defs, want 1", len(defs))
	}
	if defs[0].Kind != TypeDefAlias {
		t.Errorf("Kind = %v, want TypeDefAlias", defs[0].Kind)
	}
	if Print(defs[0].Alias) != "string" {
		t.Errorf("AliasOf = %q, want %q", Print(defs[0].Alias), "string")
	}
}

func TestAliasWithoutMetaResolvesToUnderlying(t *testing.T) {
	m := NewMapper(nil)

	pkg := types.NewPackage("main", "main")
	obj := types.NewTypeName(0, pkg, "MyStr", nil)
	alias := types.NewAlias(obj, types.Typ[types.String])

	got := Print(m.Tree(alias))
	if got != "string" {
		t.Errorf("Convert(MyStr alias) = %q, want %q (no meta → resolve to underlying)", got, "string")
	}
	if len(m.Defs()) != 0 {
		t.Errorf("should produce no defs for unregistered alias")
	}
}

func TestCollisionRename(t *testing.T) {
	authPkg := types.NewPackage("github.com/app/auth", "auth")
	modelsPkg := types.NewPackage("github.com/app/models", "models")

	authTokenField := types.NewField(0, authPkg, "Token", types.Typ[types.String], false)
	authUser := types.NewNamed(
		types.NewTypeName(0, authPkg, "User", nil),
		types.NewStruct([]*types.Var{authTokenField}, []string{`json:"token"`}),
		nil,
	)

	modelsNameField := types.NewField(0, modelsPkg, "Name", types.Typ[types.String], false)
	modelsUser := types.NewNamed(
		types.NewTypeName(0, modelsPkg, "User", nil),
		types.NewStruct([]*types.Var{modelsNameField}, []string{`json:"name"`}),
		nil,
	)

	m := NewMapper(nil)
	m.Tree(authUser)
	m.Tree(modelsUser)

	defs := m.Defs()
	if len(defs) != 2 {
		t.Fatalf("got %d defs, want 2 (both Users should be registered)", len(defs))
	}

	names := map[string]bool{}
	for _, d := range defs {
		if names[d.Name] {
			t.Fatalf("collision not resolved: duplicate name %q", d.Name)
		}
		names[d.Name] = true
	}

	if !names["AuthUser"] {
		t.Errorf("expected AuthUser in defs, got %v", names)
	}
	if !names["ModelsUser"] {
		t.Errorf("expected ModelsUser in defs, got %v", names)
	}
}

func TestNoCollisionSameOutput(t *testing.T) {
	pkg := types.NewPackage("main", "main")
	nameField := types.NewField(0, pkg, "Name", types.Typ[types.String], false)
	user := types.NewNamed(
		types.NewTypeName(0, pkg, "User", nil),
		types.NewStruct([]*types.Var{nameField}, []string{`json:"name"`}),
		nil,
	)

	m := NewMapper(nil)
	resolved := Print(m.Resolve(m.Tree(user)))
	if resolved != "User" {
		t.Errorf("Resolve(Convert(User)) = %q, want %q (no collision → short name)", resolved, "User")
	}

	defs := m.Defs()
	if len(defs) != 1 {
		t.Fatalf("got %d defs, want 1", len(defs))
	}
	if defs[0].Name != "User" {
		t.Errorf("def Name = %q, want %q", defs[0].Name, "User")
	}
}

func TestCollisionInFieldRef(t *testing.T) {
	authPkg := types.NewPackage("github.com/app/auth", "auth")
	modelsPkg := types.NewPackage("github.com/app/models", "models")

	authTokenField := types.NewField(0, authPkg, "Token", types.Typ[types.String], false)
	authUser := types.NewNamed(
		types.NewTypeName(0, authPkg, "User", nil),
		types.NewStruct([]*types.Var{authTokenField}, []string{`json:"token"`}),
		nil,
	)

	modelsNameField := types.NewField(0, modelsPkg, "Name", types.Typ[types.String], false)
	modelsUser := types.NewNamed(
		types.NewTypeName(0, modelsPkg, "User", nil),
		types.NewStruct([]*types.Var{modelsNameField}, []string{`json:"name"`}),
		nil,
	)

	m := NewMapper(nil)

	// Resolving before the collision exists caches names that converting
	// models.User must invalidate.
	sliceType := types.NewSlice(authUser)
	Print(m.Resolve(m.Tree(sliceType)))

	m.Tree(modelsUser)

	resolved := Print(m.Resolve(m.Tree(sliceType)))
	if resolved != "AuthUser[]" {
		t.Errorf("Resolve(Convert([]auth.User)) = %q, want %q", resolved, "AuthUser[]")
	}
}

func TestCollisionInGenericRef(t *testing.T) {
	authPkg := types.NewPackage("github.com/app/auth", "auth")
	modelsPkg := types.NewPackage("github.com/app/models", "models")

	authUser := types.NewNamed(
		types.NewTypeName(0, authPkg, "User", nil),
		types.NewStruct(
			[]*types.Var{types.NewField(0, authPkg, "Token", types.Typ[types.String], false)},
			[]string{`json:"token"`},
		),
		nil,
	)
	modelsUser := types.NewNamed(
		types.NewTypeName(0, modelsPkg, "User", nil),
		types.NewStruct(
			[]*types.Var{types.NewField(0, modelsPkg, "Name", types.Typ[types.String], false)},
			[]string{`json:"name"`},
		),
		nil,
	)

	m := NewMapper(nil)

	mapType := types.NewMap(types.Typ[types.String], authUser)
	m.Tree(mapType)
	m.Tree(modelsUser)

	resolved := Print(m.Resolve(m.Tree(mapType)))
	if resolved != "Record<string, AuthUser>" {
		t.Errorf("Resolve(Convert(map[string]auth.User)) = %q, want %q", resolved, "Record<string, AuthUser>")
	}
}

func TestCollisionThreePackages(t *testing.T) {
	pkg1 := types.NewPackage("github.com/app/auth", "auth")
	pkg2 := types.NewPackage("github.com/app/models", "models")
	pkg3 := types.NewPackage("github.com/app/admin", "admin")

	mkUser := func(pkg *types.Package, fieldName string) *types.Named {
		return types.NewNamed(
			types.NewTypeName(0, pkg, "User", nil),
			types.NewStruct(
				[]*types.Var{types.NewField(0, pkg, fieldName, types.Typ[types.String], false)},
				[]string{`json:"` + strings.ToLower(fieldName) + `"`},
			),
			nil,
		)
	}

	m := NewMapper(nil)
	m.Tree(mkUser(pkg1, "Token"))
	m.Tree(mkUser(pkg2, "Name"))
	m.Tree(mkUser(pkg3, "Role"))

	defs := m.Defs()
	if len(defs) != 3 {
		t.Fatalf("got %d defs, want 3", len(defs))
	}

	names := map[string]bool{}
	for _, d := range defs {
		if names[d.Name] {
			t.Fatalf("collision not resolved: duplicate name %q", d.Name)
		}
		names[d.Name] = true
	}

	if !names["AuthUser"] || !names["ModelsUser"] || !names["AdminUser"] {
		t.Errorf("expected AuthUser, ModelsUser, AdminUser; got %v", names)
	}
}

func TestExtendsTokenResolution(t *testing.T) {
	pkg := types.NewPackage("github.com/app/models", "models")

	// type Base struct { ID string `json:"id"` }
	baseIDField := types.NewField(0, pkg, "ID", types.Typ[types.String], false)
	baseStruct := types.NewStruct([]*types.Var{baseIDField}, []string{`json:"id"`})
	base := types.NewNamed(types.NewTypeName(0, pkg, "Base", nil), baseStruct, nil)

	// type User struct { Base `tstype:",extends"`; Name string `json:"name"` }
	embeddedBase := types.NewField(0, pkg, "Base", base, true)
	nameField := types.NewField(0, pkg, "Name", types.Typ[types.String], false)
	userStruct := types.NewStruct(
		[]*types.Var{embeddedBase, nameField},
		[]string{`tstype:",extends"`, `json:"name"`},
	)
	user := types.NewNamed(types.NewTypeName(0, pkg, "User", nil), userStruct, nil)

	m := NewMapper(nil)
	m.Tree(user)
	defs := m.Defs()

	var userDef *TypeDef
	for i := range defs {
		if defs[i].Name == "User" {
			userDef = &defs[i]
			break
		}
	}
	if userDef == nil {
		t.Fatal("User def not found")
	}

	if len(userDef.Bases) != 1 {
		t.Fatalf("User.Extends = %v, want 1 entry", userDef.Bases)
	}
	if Print(userDef.Bases[0]) != "Base" {
		t.Errorf("User.Extends[0] = %q, want %q", Print(userDef.Bases[0]), "Base")
	}

	for _, f := range userDef.Fields {
		if f.Name == "id" {
			t.Error("User should not have 'id' field — extended fields should not be flattened")
		}
	}
}

// Two packages with the same name need more than the last path segment.
func TestCollisionRenameUsesEnoughPackagePath(t *testing.T) {
	first := types.NewPackage("github.com/app/a/models", "models")
	second := types.NewPackage("github.com/app/b/models", "models")
	user := func(pkg *types.Package, field string) *types.Named {
		return types.NewNamed(
			types.NewTypeName(0, pkg, "User", nil),
			types.NewStruct([]*types.Var{types.NewField(0, pkg, field, types.Typ[types.String], false)}, []string{`json:"` + strings.ToLower(field) + `"`}),
			nil,
		)
	}
	m := NewMapper(nil)
	m.Tree(user(first, "Name"))
	m.Tree(user(second, "Email"))
	names := map[string]bool{}
	for _, d := range m.Defs() {
		names[d.Name] = true
	}
	if !names["AModelsUser"] || !names["BModelsUser"] || len(names) != 2 {
		t.Fatalf("expected AModelsUser and BModelsUser, got %v", names)
	}
}

func TestInlineStructEmptyWhenNoExportedFields(t *testing.T) {
	m := NewMapper(nil)
	pkg := types.NewPackage("example.com/app", "app")
	st := types.NewStruct([]*types.Var{
		types.NewField(0, pkg, "hidden", types.Typ[types.String], false),
		types.NewField(0, pkg, "Skipped", types.Typ[types.String], false),
	}, []string{"", `json:"-"`})

	if got := Print(m.Resolve(m.Tree(st))); got != "Record<string, never>" {
		t.Errorf("inlineStruct(empty) = %q, want Record<string, never>", got)
	}
}
