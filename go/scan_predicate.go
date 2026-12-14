// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "unicode/utf8"

// scanPredicate binds a small, pure predicate to decoded scalar
// slots. It never fetches data or changes index membership. All required HASH
// columns decode first, including projected fields of rows rejected here.
// Unsupported expressions retain evalEnv's complete row-map path.
type scanPredicate struct {
	fields   []string
	values   []Value
	root     func() (Value, error)
	extended bool
}

func (p *scanPredicate) matches() (bool, error) {
	v, err := p.root()
	if err != nil {
		return false, err
	}
	b, valid := truthy(v)
	return valid && b, nil
}

func bindScanPredicate(expr Expr, types map[string]ColType, params []Value, zone tzZone) *scanPredicate {
	return bindScalarScanPredicate(expr, types, params, zone, false)
}

// Keep early memory prefilters and other callers on the original integer
// and boolean binder. This variant is used after a managed aggregate has
// selected and validated its source.
func bindManagedAggregatePredicate(expr Expr, types map[string]ColType, params []Value, zone tzZone) *scanPredicate {
	return bindScalarScanPredicate(expr, types, params, zone, true)
}

func bindScalarScanPredicate(expr Expr, types map[string]ColType, params []Value, zone tzZone, allowExtended bool) *scanPredicate {
	p := &scanPredicate{}
	slots := map[string]int{}
	nodes := 0
	scalar := func(t ColType) bool {
		if t.Kind.isInteger() || t.Kind == KindBool || t.Kind == KindNull {
			return true
		}
		if allowExtended && (plainScanText(t) || t.Kind == KindDecimal && t.Alias == "") {
			p.extended = true
			return true
		}
		return false
	}
	var paramTypes []ColType
	if allowExtended && len(params) != 0 {
		paramTypes = make([]ColType, len(params))
		for i, param := range params {
			paramTypes[i] = param.T
		}
	}
	var bind func(Expr) (func() (Value, error), bool)
	bind = func(expr Expr) (func() (Value, error), bool) {
		nodes++
		// Also keeps large literal IN lists on their established hash-set path.
		if nodes > 32 {
			return nil, false
		}
		switch x := expr.(type) {
		case *ColumnRef:
			typ, ok := types[x.Name]
			if !ok || !scalar(typ) || x.Outer != 0 || x.item != "" || x.outerAgg != nil || x.whole != nil {
				return nil, false
			}
			slot, ok := slots[x.Name]
			if !ok {
				slot = len(p.fields)
				slots[x.Name] = slot
				p.fields = append(p.fields, x.Name)
			}
			return func() (Value, error) { return p.values[slot], nil }, true
		case *Literal:
			if x.Unknown && !(allowExtended && plainScanText(x.V.T)) || !scalar(x.V.T) {
				return nil, false
			}
			return func() (Value, error) { return x.V, nil }, true
		case *Param:
			if x.Index < 0 || x.Index >= len(params) || !scalar(params[x.Index].T) {
				return nil, false
			}
			v := params[x.Index]
			return func() (Value, error) { return v, nil }, true
		case *IsNull:
			child, ok := bind(x.X)
			if !ok {
				return nil, false
			}
			return func() (Value, error) {
				v, err := child()
				return boolValue(v.Null != x.Not), err
			}, true
		case *Unary:
			if x.Op != "NOT" {
				return nil, false
			}
			child, ok := bind(x.X)
			if !ok {
				return nil, false
			}
			return func() (Value, error) {
				v, err := child()
				if err != nil {
					return Value{}, err
				}
				b, valid := truthy(v)
				if !valid {
					return nullValue(typeBool), nil
				}
				return boolValue(!b), nil
			}, true
		case *Binary:
			if x.nested || x.Op != "AND" && x.Op != "OR" && !isComparison(x.Op) && !isDistinctOp(x.Op) {
				return nil, false
			}
			if allowExtended && (x.Op == "OR" || x.Op == "=") {
				if list, ok := scanPrefixList(x, types); ok {
					read, ok := bind(list.column)
					if !ok {
						return nil, false
					}
					return func() (Value, error) {
						value, err := read()
						if err != nil {
							return Value{}, err
						}
						if value.Null {
							return nullValue(typeBool), nil
						}
						if _, ok := list.values[scanTextPrefix(value.S, list.length)]; ok {
							return boolValue(true), nil
						}
						if list.hasNull {
							return nullValue(typeBool), nil
						}
						return boolValue(false), nil
					}, true
				}
			}
			if allowExtended && (isComparison(x.Op) || isDistinctOp(x.Op)) {
				leftType, leftErr := inferType(x.L, types, paramTypes)
				rightType, rightErr := inferType(x.R, types, paramTypes)
				if leftErr != nil || rightErr != nil || leftType.Kind != KindNull && rightType.Kind != KindNull &&
					!compareNeverFails(leftType, rightType) {
					return nil, false
				}
			}
			left, ok := bind(x.L)
			if !ok {
				return nil, false
			}
			right, ok := bind(x.R)
			if !ok {
				return nil, false
			}
			return func() (Value, error) {
				l, err := left()
				if err != nil {
					return Value{}, err
				}
				lb, lok := truthy(l)
				if x.Op == "AND" && lok && !lb {
					return boolValue(false), nil
				}
				if x.Op == "OR" && lok && lb {
					return boolValue(true), nil
				}
				r, err := right()
				if err != nil {
					return Value{}, err
				}
				rb, rok := truthy(r)
				switch x.Op {
				case "AND":
					if rok && !rb {
						return boolValue(false), nil
					}
					if lok && rok {
						return boolValue(true), nil
					}
					return nullValue(typeBool), nil
				case "OR":
					if rok && rb {
						return boolValue(true), nil
					}
					if lok && rok {
						return boolValue(false), nil
					}
					return nullValue(typeBool), nil
				default:
					return binaryOp(x.Op, l, r, zone)
				}
			}, true
		}
		return nil, false
	}
	var ok bool
	p.root, ok = bind(expr)
	if !ok || len(p.fields) == 0 {
		return nil
	}
	p.values = make([]Value, len(p.fields))
	return p
}

func plainScanText(t ColType) bool {
	return t.Kind == KindString && !t.Fixed && t.Collation == "" && t.Alias == ""
}

type scanPrefixSpec struct {
	column     *ColumnRef
	expression *Func
	length     int
	values     map[string]struct{}
	hasNull    bool
}

// The parser expresses IN as ORs of equalities. Compile a short homogeneous
// prefix list to one extraction and membership check per row.
func scanPrefixList(expr Expr, types map[string]ColType) (scanPrefixSpec, bool) {
	const maxTerms = 12
	var terms [maxTerms]Expr
	return scanPrefixListWithBuffer(expr, types, terms[:])
}

func scanPrefixListWithBuffer(expr Expr, types map[string]ColType, terms []Expr) (scanPrefixSpec, bool) {
	count := 0
	for {
		if count == len(terms) {
			return scanPrefixSpec{}, false
		}
		binary, ok := expr.(*Binary)
		if !ok || binary.nested {
			return scanPrefixSpec{}, false
		}
		if binary.Op != "OR" {
			terms[count] = expr
			count++
			break
		}
		terms[count] = binary.R
		count++
		expr = binary.L
	}
	var spec scanPrefixSpec
	for _, term := range terms[:count] {
		equality, ok := term.(*Binary)
		if !ok || equality.Op != "=" || equality.nested {
			return scanPrefixSpec{}, false
		}
		call, ok := equality.L.(*Func)
		constant, literal := equality.R.(*Literal)
		if !ok || !literal || call.Name != "SUBSTRING" && call.Name != "SUBSTR" ||
			len(call.Args) != 3 || call.quotedCase || call.Star || call.Distinct ||
			call.Filter != nil || len(call.OrderBy) != 0 || call.WithinGroup ||
			call.Nulls != NullsUnspecified || call.JSON != nil {
			return scanPrefixSpec{}, false
		}
		ref, column := call.Args[0].(*ColumnRef)
		start, first := call.Args[1].(*Literal)
		length, last := call.Args[2].(*Literal)
		if !column || !first || !last || ref.Outer != 0 || ref.item != "" || ref.outerAgg != nil ||
			ref.whole != nil || !plainScanText(types[ref.Name]) ||
			!start.V.T.Kind.isInteger() || start.V.Null || start.V.I != 1 ||
			!length.V.T.Kind.isInteger() || length.V.Null || length.V.I < 0 || length.V.I > 32 {
			return scanPrefixSpec{}, false
		}
		if spec.column == nil {
			spec.column, spec.length = ref, int(length.V.I)
			spec.expression = call
			spec.values = make(map[string]struct{}, count)
		} else if !exprEqual(spec.column, ref) || spec.length != int(length.V.I) {
			return scanPrefixSpec{}, false
		}
		if constant.V.Null {
			spec.hasNull = true
		} else if plainScanText(constant.V.T) {
			spec.values[constant.V.S] = struct{}{}
		} else {
			return scanPrefixSpec{}, false
		}
	}
	return spec, true
}

func scanTextPrefix(value string, count int) string {
	end := 0
	for i := 0; i < count && end < len(value); i++ {
		r, width := utf8.DecodeRuneInString(value[end:])
		if r == utf8.RuneError && width == 1 {
			// The ordinary SUBSTRING evaluator replaces invalid UTF-8 when
			// converting to runes. Take the same path for legacy stored text.
			runes := []rune(value)
			return string(runes[:min(count, len(runes))])
		}
		end += width
	}
	return value[:end]
}
