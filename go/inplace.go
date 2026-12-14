// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

// Key-row tables over application HASHes
//
// Live HASH tables, unmanaged registrations and foreign indexes read an
// application's HASHes without copying them (tableMeta.Adopted). AdoptHashes
// itself now imports a managed copy by default (adopt.go, snapshot_import.go)
// and no longer adopts in place. The driver writes nothing extra into those
// HASHes; such a table has:
//
//   - its rows identified by their keys (KeyRows, see keyrows.go): every
//     HASH under the prefix with no ':' after it, whatever its key, is a
//     row, including those the application writes later.
//   - a search index in the driver's format: each column as indexAttrArgs
//     makes it, and a __rowid NUMERIC attribute that no HASH needs (FT.CREATE
//     needs one attribute, and noMatchQuery names it), or the application's
//     existing index when its attributes can serve (appindex.go).
//     FILTER (rowKeyFilter) leaves out the HASHes that aren't rows.
//   - per-column native numeric or application text encoding. Text boolean
//     and date/time columns are parsed by SQL casts, never indexed as numbers,
//     and evaluated in the driver (textencoding.go).
//   - the table's metadata, marked adopted (see refuseAdopted for what the
//     driver then refuses), and its prefix registered.
//
// redis-adbc v0.0.11 identified an adopted table's rows by __rowid, which
// it wrote into each HASH whose key ended in an integer. The driver refuses
// such a table (errAdoptedByRowID), but DROP TABLE drops it.

// ChecklistSQLInPlace names the SQL readiness checklist of a HASH report. The
// name predates managed imports and is kept for report compatibility.
const ChecklistSQLInPlace = "sql_in_place"

// keyStats counts the HASH keys under a prefix, and those that adopting
// makes rows (isRowKey).
type keyStats struct {
	keys     int64
	rows     int64
	nested   int64 // keys with another ':' after the prefix
	nestedEx string
}

// add counts a key, and reports whether it is a row.
func (k *keyStats) add(key, prefix string) bool {
	k.keys++
	if isRowKey(prefix, key) {
		k.rows++
		return true
	}
	k.nested++
	if k.nestedEx == "" {
		k.nestedEx = key
	}
	return false
}

// verb picks the form for n things.
func verb(n int64, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
