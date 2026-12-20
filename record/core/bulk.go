package core

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/mbriggs/grail/arel"

	"github.com/mbriggs/grail/internal/catalogsql"
)

// Row holds assignments for one input row. The column order may vary across rows.
type Row[T any] = []Assignment[T]

// Targets identifies columns of one model for conflict detection or updates.
type Targets[T any] = []arel.Target[*T]

// InsertOptions skips conflicts with any unique key by default. UniqueBy
// limits skipping to one index. Strict propagates every constraint error.
type InsertOptions[T any] struct {
	CreateFrom     arel.Scope[*T] // Supply creation attributes, not an update filter.
	UniqueIndex    string         // Exact catalog name. Exclusive with UniqueBy and IndexWhere.
	UniqueBy       Targets[T]
	IndexWhere     []Predicate[T]
	Strict         bool
	SkipTimestamps bool // Suppress automatic timestamps for this statement only.
}

// UpsertOptions uses the primary key by default. IndexWhere identifies a
// partial index. UpdateOnly narrows the columns copied from the input.
type UpsertOptions[T any] struct {
	CreateFrom     arel.Scope[*T] // Supply creation attributes, not an update filter.
	UniqueIndex    string         // Exact catalog name. Exclusive with UniqueBy and IndexWhere.
	UniqueBy       Targets[T]
	IndexWhere     []Predicate[T]
	UpdateOnly     Targets[T]
	UpdateSet      Row[T]         // Explicit conflict assignments instead of copied columns and automatic timestamps.
	UpdateWhere    []Predicate[T] // Conditions on DO UPDATE, independent of index inference.
	SkipTimestamps bool           // Suppress automatic timestamps for this statement only.
}

// UniqueIndex is generated from the trusted schema of one model. TargetSQL
// is a native inference clause. PostgreSQL constraints use Constraint instead.
type UniqueIndex struct {
	Name       string
	Constraint string
	TargetSQL  string
	Columns    []string
	Dialect    arel.Dialect
}

// WithUniqueIndexes snapshots the generated catalog for named conflict targets.
func (s StoreFor[T, D]) WithUniqueIndexes(indexes ...UniqueIndex) StoreFor[T, D] {
	s.indexes = slices.Clone(indexes)
	for i := range s.indexes {
		s.indexes[i].Columns = slices.Clone(s.indexes[i].Columns)
	}
	return s
}

func (s StoreFor[T, D]) conflict(m arel.Mutation[*T], name string, target Targets[T], where []Predicate[T], upsert bool) (arel.Mutation[*T], []string, error) {
	if name != "" {
		if target != nil || len(where) > 0 {
			return m, nil, fmt.Errorf("%s: UniqueIndex cannot be combined with UniqueBy or IndexWhere", s.table)
		}
		for _, idx := range s.indexes {
			if idx.Name != name {
				continue
			}
			if idx.Constraint != "" {
				return m.OnConstraint(idx.Constraint), idx.Columns, nil
			}
			return m.OnConflictSQL(idx.Dialect, catalogsql.Trusted(idx.TargetSQL)), idx.Columns, nil
		}
		return m, nil, fmt.Errorf("%s: no usable unique index named %q", s.table, name)
	}
	if target == nil && upsert {
		if len(s.keys) == 0 || len(where) > 0 {
			return m, nil, fmt.Errorf("%s: explicit conflict columns required", s.table)
		}
		for _, key := range s.keys {
			target = append(target, arel.ColumnTarget[*T](key))
		}
	}
	keys, err := columnNames(target)
	if err != nil {
		return m, nil, err
	}
	return m.OnConflict(target...).ConflictWhere(where...), keys, nil
}

// WithBulkScanner lets the adapter pin the RETURNING projection and scan
// every affected row using the same mapping as a single create.
func (s StoreFor[T, D]) WithBulkScanner(scan func(context.Context, D, arel.Mutation[*T]) ([]T, error)) StoreFor[T, D] {
	s.collect = scan
	return s
}

func (s StoreFor[T, D]) collectBulk(ctx context.Context, db D, m arel.Mutation[*T]) ([]T, error) {
	if s.collect == nil {
		return nil, fmt.Errorf("%s: missing bulk scanner", s.table)
	}
	rows, err := s.collect(ctx, db, m)
	if err == nil && s.snapshot != nil {
		for i := range rows {
			s.snapshot(&rows[i])
		}
	}
	return rows, err
}

// InsertAll issues one statement and returns only inserted rows.
func (s StoreFor[T, D]) InsertAll(ctx context.Context, db D, rows []Row[T], opts InsertOptions[T]) ([]T, error) {
	if len(rows) == 0 {
		return []T{}, nil
	}
	m, err := s.BuildInsert(rows, opts)
	if err != nil {
		return nil, err
	}
	return s.collectBulk(ctx, db, m)
}

// BuildInsert applies the generated write policy to a nonempty batch.
// The statement has no RETURNING clause until the caller supplies one.
func (s StoreFor[T, D]) BuildInsert(rows []Row[T], opts InsertOptions[T]) (arel.Mutation[*T], error) {
	if len(rows) == 0 {
		return arel.Mutation[*T]{}, fmt.Errorf("%s: cannot build an empty bulk write", s.table)
	}
	if opts.Strict && (opts.UniqueIndex != "" || opts.UniqueBy != nil || len(opts.IndexWhere) > 0) {
		return arel.Mutation[*T]{}, fmt.Errorf("%s: strict insert cannot skip conflicts", s.table)
	}
	if opts.SkipTimestamps {
		s.timestamps, s.updateOnly = nil, nil
	}
	m, _, err := s.bulkRows(rows, opts.CreateFrom)
	if err != nil {
		return arel.Mutation[*T]{}, err
	}
	if !opts.Strict {
		m, _, err = s.conflict(m, opts.UniqueIndex, opts.UniqueBy, opts.IndexWhere, false)
		if err != nil {
			return arel.Mutation[*T]{}, err
		}
	}
	return m, nil
}

// UpsertAll returns inserted or updated rows. A conflict with no writable
// update columns is skipped. This bulk operation has no expected-version check.
func (s StoreFor[T, D]) UpsertAll(ctx context.Context, db D, rows []Row[T], opts UpsertOptions[T]) ([]T, error) {
	if len(rows) == 0 {
		return []T{}, nil
	}
	m, err := s.BuildUpsert(rows, opts)
	if err != nil {
		return nil, err
	}
	return s.collectBulk(ctx, db, m.Returning())
}

// BuildUpsert applies the generated write policy to a nonempty batch.
// The statement has no RETURNING clause until the caller supplies one.
func (s StoreFor[T, D]) BuildUpsert(rows []Row[T], opts UpsertOptions[T]) (arel.Mutation[*T], error) {
	if len(rows) == 0 {
		return arel.Mutation[*T]{}, fmt.Errorf("%s: cannot build an empty bulk write", s.table)
	}
	if opts.SkipTimestamps {
		s.timestamps, s.updateOnly = nil, nil
	}
	m, supplied, err := s.bulkRows(rows, opts.CreateFrom)
	if err != nil {
		return arel.Mutation[*T]{}, err
	}
	m, keys, err := s.conflict(m, opts.UniqueIndex, opts.UniqueBy, opts.IndexWhere, true)
	if err != nil {
		return arel.Mutation[*T]{}, err
	}
	changes, err := s.conflictChanges(supplied, keys, opts)
	if err != nil {
		return arel.Mutation[*T]{}, err
	}
	if opts.UpdateWhere != nil && (len(opts.UpdateWhere) == 0 || len(changes) == 0) {
		return arel.Mutation[*T]{}, fmt.Errorf("%s: UpdateWhere requires predicates and conflict assignments", s.table)
	}
	return m.Set(changes...).Where(opts.UpdateWhere...), nil
}

func (s StoreFor[T, D]) conflictChanges(supplied Row[T], keys []string, opts UpsertOptions[T]) (Row[T], error) {
	if opts.UpdateSet != nil {
		return s.explicitConflictChanges(keys, opts)
	}
	var allowed []string
	for _, field := range supplied {
		name := field.Name()
		if !slices.Contains(s.keys, name) && !slices.Contains(keys, name) && !creationStamp(name) {
			allowed = append(allowed, name)
		}
	}
	if opts.UpdateOnly != nil {
		selected, err := columnNames(opts.UpdateOnly)
		if err != nil {
			return nil, err
		}
		for _, name := range selected {
			if !slices.Contains(allowed, name) {
				return nil, fmt.Errorf("%s: cannot update %q on conflict", s.table, name)
			}
		}
		allowed = selected
	}
	if len(allowed) == 0 {
		return nil, nil
	}
	return s.upsertChanges(allowed, keys), nil
}

func columnNames[T any](cols Targets[T]) ([]string, error) {
	if cols != nil && len(cols) == 0 {
		return nil, fmt.Errorf("record: empty column list")
	}
	names := make([]string, len(cols))
	for i, col := range cols {
		if col == nil {
			return nil, fmt.Errorf("record: missing column")
		}
		name := arel.Name(col)
		if name == "" || slices.Contains(names[:i], name) {
			return nil, fmt.Errorf("record: invalid or duplicate column %q", name)
		}
		names[i] = name
	}
	return names, nil
}

// Compare the column sets after applying the scope and before adding
// generated timestamps. Only supplied columns participate in upsert updates.
func (s StoreFor[T, D]) bulkRows(input []Row[T], source arel.Scope[*T]) (arel.Mutation[*T], Row[T], error) {
	m := arel.Insert[*T](s.schema, s.table)
	var scope Row[T]
	if source != nil {
		fields, err := arel.Query(source).ScopeForCreate(s.schema, s.table)
		if err != nil {
			return m, nil, err
		}
		scope = fields
	}
	positions := make(map[string]int, len(input[0])+len(scope))
	for j, a := range input[0] {
		if _, ok := positions[a.Name()]; ok {
			return m, nil, fmt.Errorf("%s: duplicate column %q", s.table, a.Name())
		}
		positions[a.Name()] = j
	}
	for _, a := range scope {
		if _, ok := positions[a.Name()]; !ok {
			positions[a.Name()] = len(positions)
		}
	}
	var supplied Row[T]
	rows := make([]Row[T], len(input))
	for i, row := range input {
		ordered, err := s.orderBulkRow(row, scope, positions, i)
		if err != nil {
			return m, nil, err
		}
		if i == 0 {
			supplied = ordered
		}
		fields, err := s.changes(ordered, false)
		if err != nil {
			return m, nil, fmt.Errorf("row %d: %w", i+1, err)
		}
		rows[i] = fields
	}
	if len(rows[0]) == 0 {
		if len(rows) > 1 {
			return m, nil, fmt.Errorf("%s: DEFAULT VALUES requires a single row", s.table)
		}
		return m.DefaultValues(), supplied, nil
	}
	return m.Rows(rows...), supplied, nil
}

// WithPostgresBinaryEquality snapshots the generated mapping from column
// names to pg_catalog send functions when native equality is absent or lossy.
// This affects only the decision to advance automatic upsert timestamps.
func (s StoreFor[T, D]) WithPostgresBinaryEquality(send map[string]string) StoreFor[T, D] {
	s.binarySend = maps.Clone(send)
	return s
}

func (s StoreFor[T, D]) sameOnConflict(name string) Predicate[T] {
	send := s.binarySend[name]
	if send == "" {
		return arel.ColumnSameAsExcluded[*T](name)
	}
	col := arel.Column[*T, any](name)
	current := arel.CallIn[*T, []byte]("pg_catalog", send, col)
	proposed := arel.CallIn[*T, []byte]("pg_catalog", send, col.Excluded())
	return current.IsNotDistinctFromExpr(proposed)
}

func (s StoreFor[T, D]) upsertChanges(names, keys []string) Row[T] {
	var changes Row[T]
	autoStamps := slices.DeleteFunc(s.updateStamps(), func(name string) bool {
		return slices.Contains(names, name) || slices.Contains(keys, name)
	})
	var same Predicate[T]
	for i, name := range names {
		changes = append(changes, arel.ColumnSetExcluded[*T](name))
		if len(autoStamps) == 0 {
			continue
		}
		equal := s.sameOnConflict(name)
		if i == 0 {
			same = equal
		} else {
			same = same.And(equal)
		}
	}
	if s.versioned {
		changes = append(changes, arel.ColumnIncrement[*T]("lock_version", 1))
	}
	for _, name := range autoStamps {
		changes = append(changes, arel.ColumnSetWhen[*T](name, same, s.clock(name, s.touch)))
	}
	return changes
}

func (s StoreFor[T, D]) explicitConflictChanges(keys []string, opts UpsertOptions[T]) (Row[T], error) {
	if opts.UpdateOnly != nil || len(opts.UpdateSet) == 0 {
		return nil, fmt.Errorf("%s: UpdateSet requires assignments and cannot be combined with UpdateOnly", s.table)
	}
	for _, a := range opts.UpdateSet {
		if creationStamp(a.Name()) || slices.Contains(keys, a.Name()) {
			return nil, fmt.Errorf("%s: cannot update %q on conflict", s.table, a.Name())
		}
	}
	// The caller controls update timestamps. Keep the store's normal
	// writable-column checks and version increment.
	s.timestamps, s.updateOnly = nil, nil
	return s.changes(opts.UpdateSet, true)
}

func (s StoreFor[T, D]) orderBulkRow(row, scope Row[T], positions map[string]int, i int) (Row[T], error) {
	ordered := make(Row[T], len(positions))
	count := 0
	for _, a := range row {
		j, ok := positions[a.Name()]
		if !ok || a.Name() == "" || ordered[j].Name() != "" {
			return nil, fmt.Errorf("%s: inconsistent column %q in row %d", s.table, a.Name(), i+1)
		}
		ordered[j] = a
		count++
	}
	for _, a := range scope {
		j := positions[a.Name()]
		if ordered[j].Name() == "" {
			count++
		}
		ordered[j] = a
	}
	if count != len(positions) {
		return nil, fmt.Errorf("%s: inconsistent columns in row %d", s.table, i+1)
	}
	return ordered, nil
}
