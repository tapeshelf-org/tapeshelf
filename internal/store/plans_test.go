package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// generated returns the SQL of the queries in gen/<file>.sql.go by name, as it
// runs.
func generated(t *testing.T, file string) map[string]string {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), "gen/"+file+".sql.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	queries := map[string]string{}
	ast.Inspect(parsed, func(n ast.Node) bool {
		constant, ok := n.(*ast.ValueSpec)
		if !ok || len(constant.Values) != 1 {
			return true
		}
		if literal, ok := constant.Values[0].(*ast.BasicLit); ok {
			text, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			name, _, _ := strings.Cut(strings.TrimPrefix(text, "-- name: "), " ")
			queries[name] = text
		}
		return true
	})
	return queries
}

var parameter = regexp.MustCompile(`\?\d*`)

// plan returns the steps in which SQLite runs a query.
func plan(t *testing.T, s *Store, query string) []string {
	t.Helper()
	// Either all parameters have a number or none has.
	args := 0
	for _, p := range parameter.FindAllString(query, -1) {
		n, err := strconv.Atoi(p[1:])
		if err != nil {
			n = args + 1
		}
		args = max(args, n)
	}
	rows, err := s.writer.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, make([]any, args)...)
	if err != nil {
		t.Fatalf("%v in %s", err, query)
	}
	defer rows.Close()
	var steps []string
	for rows.Next() {
		var id, parent, unused int
		var step string
		if err := rows.Scan(&id, &parent, &unused, &step); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, step)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return steps
}

// scan returns a step that reads a whole table or index that grows with the
// number of files, or "".
func scan(steps []string) string {
	for _, step := range steps {
		if _, scanned, ok := strings.Cut(step, "SCAN "); ok && large[strings.Fields(scanned)[0]] {
			return step
		}
	}
	return ""
}

// large has the tables that grow with the number of files, under their names in
// the queries.
var large = map[string]bool{
	"dirs": true, "d": true, "p": true, "items": true, "contents": true, "c": true, "files": true, "f": true, "a": true,
	"past_versions": true, "v": true, "packs": true, "pack_members": true, "m": true, "tape_files": true, "t": true, "u": true,
	"dir_tapes": true, "dir_moved_tapes": true, "photos": true, "photo_details": true, "attribute_sets": true,
	"summary_entries": true, "o": true, "n": true,
}

// rare has queries that may read a whole table. DeleteCollection does it to check
// the foreign keys. An index for that would cost space for every file. Two run when somebody
// changes a setting of a collection, and read only the rows of photos. The last one counts the
// texts in an index, before and after the old entries of an exporter are deleted.
var rare = map[string]bool{"CountDifferentTexts": true, "DeleteCollection": true, "DeletePhotoPositions": true, "DeletePhotoDetails": true}

// first has queries that go through a table until the first row, or through one that has no
// other row.
var first = map[string]bool{"HasAttributeSets": true, "SumBeforeUnreadable": true}

// sorts has queries that may sort. SumElsewhere adds up the files of one tape, into as many
// rows as there are folders with files that exist nowhere else. SumBeforeUnreadable looks for
// the first of the files that cannot be read. CountMissingOnTapes and CountLeftUnreadable count a file once
// for each tape.
// ListTapesBelow keeps each tape once, of a few, and ListMonthsOnTape and ListMonthsOnTapes sort months.
// CountSummaryEntries sorts the groups of one answer of an exporter, once after it arrived. FindSummariesByPath
// and FindSummariesByTitle sort the few entries that a search may load; see fewEntries in catalog.
// ListItemsOnTape adds up the files of one tape by item, for one print.
var sorts = map[string]bool{"ListItemsOnTape": true, "ListMonthsOnTape": true, "SumElsewhere": true, "SumUnreadableElsewhere": true, "SumUnverifiedByItem": true, "SumBeforeUnreadable": true, "CountMissingOnTapes": true, "ListNotMoved": true, "CountOnlyThere": true, "SumOnOlder": true, "SumOnlyBeside": true, "CountLeftUnreadable": true, "ListTapesBelow": true, "ListMonthsOnTapes": true, "CountSummaryEntries": true, "FindSummariesByPath": true, "FindSummariesByTitle": true}

// These are the stand-ins for the benchmark with five million files.
func TestCatalogQueryPlans(t *testing.T) {
	const byID = "USING INTEGER PRIMARY KEY (rowid=?)"
	want := map[string][]string{
		"GetCollectionTotals":     {"dirs_roots (collection_id=?)", byID},
		"ListCollections":         {"dirs_roots (collection_id=?)"},
		"SetCollection":           {byID},
		"SetCollectionStartOn":    {byID},
		"DeleteCollection":        {byID, "folders_by_collection (collection_id=?)"},
		"ListAllFolders":          {},
		"DeleteFolder":            {byID},
		"ListExclusions":          {},
		"ListAcceptedSuggestions": {},
		"DeleteExclusions":        {},
		"ListLeftOutPatterns":     {},
		"DeleteLeftOutPatterns":   {},
		"ListFirstOrder":          {},
		"DeleteFirstOrder":        {},
		"ListWriteHolds":          {},
		"DeleteWriteHold":         {"PRIMARY KEY (rowid=?)"},
		"ListFolders":             {"folders_by_collection (collection_id=?)"},
		"SetAllFoldersUnseen":     {"SCAN folders"},
		"SetFolderSeen":           {byID},
		"SetFolderScan":           {byID},
		"FinishScan":              {byID},
		"GetRootDir":              {"dirs_roots (collection_id=?)"},
		"GetDir":                  {byID},
		"FindDir":                 {"dirs_by_name (parent_id=? AND name=?)"},
		"ListDirs":                {"dirs_by_name (parent_id=? AND name>?)"},
		"NextDir":                 {"dirs_by_name (parent_id=? AND name>?)", "PRIMARY KEY (dir_id=? AND tape_id=?)"},
		"ListDirNames":            {"SEARCH d " + byID, "SEARCH p " + byID},
		"ListDirTree":             {"SEARCH d USING COVERING INDEX dirs_by_name (parent_id=?)", "SEARCH d " + byID},
		"DeleteDirs":              {byID},
		"DeleteItemsIn":           {"(dir_id=?)"},
		"DeleteItemsWithoutFiles": {byID, "PRIMARY KEY (item_id=?)", "packs_by_item (item_id=?)"},
		"GetItem":                 {byID},
		"FindItem":                {"(dir_id=? AND name=?)"},
		"SetItemsBehind":          {byID},
		"SetItemsCurrent":         {byID},
		"ListItemDirs":            {"dirs_by_name (parent_id=?)", "files_by_name (dir_id=? AND name=?)"},
		"FindItemDir":             {"dirs_by_name (parent_id=? AND name=?)", "files_by_name (dir_id=? AND name=?)"},
		"ListMisplacedFiles":      {"files_by_name (dir_id=? AND name>?)", "SEARCH i " + byID},
		"SetFileItem":             {byID, "SEARCH i " + byID},
		"ListFilesToPreview":      {"files_by_name (dir_id=? AND name>?)", "SEARCH i " + byID, "SEARCH c " + byID},
		"ListItemsToPlan":         {"items_waiting (collection_id=? AND rowid>?)"},
		"ListTapesOfDirs":         {"PRIMARY KEY (dir_id=?)"},
		"ListPartsOfItems":        {"SEARCH i " + byID, "files_by_name (dir_id=? AND name=?)", "tape_files_by_content (content_id=?)"},
		"FindContent":             {"contents_by_sha256 (sha256=? AND collection_id=?)"},
		"ListContents":            {byID, "files_by_content (content_id=? AND nas=?)"},
		"ContentIsRecorded":       {"tape_files_by_content (content_id=?)", "pack_members_by_content (content_id=?)", "tape_files_by_pack (pack_id=?)"},
		"DeleteUnusedContents":    {byID, "files_by_content", "past_versions_by_content", "tape_files_by_content", "pack_members_by_content"},
		"GetFile":                 {"SEARCH f " + byID},
		"FindFile":                {"files_by_name (dir_id=? AND name=?)"},
		"SetFile":                 {byID},
		"ListChangedSinceWritten": {"files_by_name (dir_id=?)", "PRIMARY KEY (file_id=?)", "SEARCH t USING COVERING INDEX tape_files_by_content (content_id=?)", "pack_members_by_content (content_id=?)", "SEARCH t USING COVERING INDEX tape_files_by_pack (pack_id=?)"},
		"ForgetMovesWithoutTape":  {"files_by_moved_to (moved_to=?)", "files_by_name (dir_id=?)", "SEARCH t USING COVERING INDEX tape_files_by_content (content_id=?)", "pack_members_by_content (content_id=?)", "SEARCH t USING COVERING INDEX tape_files_by_pack (pack_id=?)"},
		"DeleteFilesWithoutTape":  {"files_by_name (dir_id=?)", "PRIMARY KEY (file_id=?)", "SEARCH t USING COVERING INDEX tape_files_by_content (content_id=?)", "pack_members_by_content (content_id=?)", "SEARCH t USING COVERING INDEX tape_files_by_pack (pack_id=?)"},
		"SetFilesLeft":            {"files_by_name (dir_id=?)"},
		"SetFileUnseen":           {byID},
		"ListFilesByID":           {"SEARCH f " + byID},
		"ListKnownFiles":          {"files_by_name (dir_id=? AND name>?)", "SEARCH o " + byID, "SEARCH a " + byID},
		"ListSubdirs":             {"dirs_by_name (parent_id=?)"},
		"ListSubdirTotals":        {"dirs_by_name (parent_id=?)"},
		"ListUnreadFiles":         {"files_unread (dir_id>?)"},
		"CountUnreadFiles":        {"files_unread"},
		"ListFilesNowWithContent": {"SEARCH a " + byID, "contents_by_sha256 (sha256=?)", "files_by_content (content_id=?)"},
		"ListFilesUnsaved":        {"SEARCH f " + byID, "SEARCH c " + byID},
		"ListItemsByID":           {byID},
		"ListLaterItems":          {byID},
		"SetItemMadeBy":           {byID},
		"ListItemsInFolder":       {"items_in_folder (folder_id=? AND changed<?)"},
		"ListDirsAboveItems":      {"dirs_by_name (parent_id=? AND name>?)", "(dir_id=? AND name=?)"},
		"ListDirParents":          {"SEARCH d " + byID, "SEARCH p " + byID},
		"ListItemsAround":         {"SEARCH d " + byID, "SEARCH p " + byID, "(dir_id=? AND name=?)"},
		"FindItemInside":          {"dirs_by_name (parent_id=?)", "(dir_id=?)", "files_by_name (dir_id=? AND name=?)"},
		"SumItemsBelow":           {"dirs_by_name (parent_id=?)", "(dir_id=?)"},
		"ListLastScans":           {},
		"SetScanResult":           {byID},
		"ListScannedMounts":       {},
		"DeleteScannedMount":      {"PRIMARY KEY (path=?)"},
		"ListFolderSums":          {},
		"ListFolderStats":         {},
		"ListFolderStatsIn":       {"PRIMARY KEY (parent=?)"},
		"DeleteFolderStats":       {"PRIMARY KEY (parent=? AND name=?)"},
		"HasOtherFileWithContent": {"contents_by_sha256 (sha256=? AND collection_id=?)", "files_by_content (content_id=? AND nas=?)"},
		"ListPastVersions":        {"PRIMARY KEY (file_id=?)"},
		"GetNewestPastVersion":    {"PRIMARY KEY (file_id=?)"},
		"DeletePastVersion":       {"PRIMARY KEY (file_id=? AND n=?)"},
		"RenumberPastVersion":     {"PRIMARY KEY (file_id=? AND n=?)"},
		"DeletePackWithoutTape":   {byID, "tape_files_by_pack (pack_id=?)"},
		"GetTapeFile":             {byID},
		"SetTapeFileVerified":     {byID},
		"SetTapeFileReadable":     {byID},
		"SetPartsUnreadable":      {"tape_files_by_content (content_id=?)", byID},
		"SetTapeFilesReadable":    {"tape_files_by_position (tape_id=?)", "SEARCH u USING PRIMARY KEY (tape_file=?)"},
		"DeleteTapeFile":          {byID},
		"ListTapeFiles":           {"tape_files_by_position (tape_id=? AND (partition,start_block)>(?,?))"},
		"ListWritten":             {"tape_files_by_position (tape_id=? AND (partition,start_block)>(?,?))", "PRIMARY KEY (pack_id=? AND offset>?)"},
		"ListUnverified":          {"tape_files_by_position (tape_id=? AND (partition,start_block)>(?,?))", "SEARCH c " + byID, "SEARCH f " + byID, "SEARCH p " + byID},
		"ListItemsWaitingAgain":   {"tape_files_by_position (tape_id=?)", "PRIMARY KEY (pack_id=?)", "SEARCH f " + byID, "SEARCH c " + byID},
		"SumUnverifiedByItem":     {"tape_files_unverified (tape_id=?)", "PRIMARY KEY (pack_id=?)", "SEARCH f " + byID, "SEARCH c " + byID},
		"ListPackMembers":         {"PRIMARY KEY (pack_id=?)", "SEARCH c " + byID},
		"ListDirectLocations":     {"tape_files_by_content (content_id=?)"},
		"ListPackLocations":       {"pack_members_by_content (content_id=?)", "tape_files_by_pack (pack_id=?)"},
		"GetCatalogTotals":        {"SCAN collections", "dirs_roots (collection_id=?)"},
		"CountFilesOnTapes":       {"SCAN collections", "dirs_roots (collection_id=?)", "PRIMARY KEY (dir_id=?)"},
		"CountGoneOnTapes":        {"dirs_roots (collection_id=?)", "dirs_by_name (parent_id=?)", "files_by_name (dir_id=?)", "PRIMARY KEY (file_id=?)", byID},
		"ListFiles": {
			"files_by_name (dir_id=? AND name>?)",
			"SEARCH t USING INDEX tape_files_by_content (content_id=? AND file_id=?)",
			"SEARCH m USING COVERING INDEX pack_members_by_content (content_id=? AND file_id=?)",
			"SEARCH v USING PRIMARY KEY (file_id=?)",
			"SEARCH t USING INDEX tape_files_by_pack (pack_id=?)",
		},
	}
	want["GetLastScanBefore"] = []string{}
	want["ListGoneTotals"] = []string{"PRIMARY KEY (collection_id=? AND scan_id>?)"}
	want["ListGoneFiles"] = []string{"files_gone (scan_id=? AND nas=? AND rowid>?)", "SEARCH d " + byID}
	want["ListScansByID"] = []string{byID}
	// The lists of files and the search.
	maps.Copy(want, map[string][]string{
		"ListFilesIn":           {"files_by_name (dir_id=? AND name>?)", "SEARCH d " + byID, "SEARCH c " + byID},
		"NextDirWithGone":       {"dirs_by_name (parent_id=? AND name>?)"},
		"FirstDirWithMoved":     {"dirs_by_name (parent_id=?)"},
		"FirstMovedFile":        {"files_by_name (dir_id=?)"},
		"ListTapesIn":           {"PRIMARY KEY (dir_id=?)"},
		"ListMovedTapesIn":      {"PRIMARY KEY (dir_id=?)"},
		"ListFilesThatAreItems": {"SEARCH i " + byID, "files_by_name (dir_id=? AND name=?)"},
		"ListItemsAtDirs":       {"(dir_id=? AND name=?)"},
		"ListDirsWithDirs":      {"SEARCH d " + byID, "dirs_by_name (parent_id=?)"},
		"GetSearchProgress":     {}, "SetSearchProgress": {},
		"GetLastFile":      {"SEARCH files"},
		"ListPathsOfFiles": {"USING INTEGER PRIMARY KEY (rowid>? AND rowid<?)"},
		// M is the index of FTS5, and > and < mean that it reads only these blocks.
		"FindBlocks": {"SCAN s VIRTUAL TABLE INDEX 64:M1><"},
	})
	// What the user can keep about files.
	maps.Copy(want, map[string][]string{
		"FindOwner":            {"(uid=? AND gid=? AND mode=?)"},
		"ListOwners":           {byID},
		"SetFileOwner":         {byID},
		"FindAttributeSet":     {"attribute_sets_by_hash (hash=?)"},
		"ListAttributeSets":    {byID},
		"SetFileAttributes":    {byID},
		"TakePastDetails":      {byID, "(file_id=? AND n=?)"},
		"HasAttributeSets":     {"attribute_sets_by_hash"},
		"ForgetFileAttributes": {"files_by_attributes (attributes_id>?)"},
		"ForgetPastAttributes": {"past_versions_by_attributes (attributes_id>?)"},
		"ListContentTypes":     {byID},
		"SetContentType":       {byID, "(name=?)"},
	})
	want["ListFilesNowWithContents"] = []string{"files_by_content (content_id=?)"}
	want["ListFilesOnceWithContents"] = []string{"past_versions_by_content (content_id=?)"}
	want["ListItemsByID"] = []string{byID}
	want["ListPhotoContents"] = []string{"SEARCH c " + byID, "SEARCH p " + byID}
	want["ListPhotoDetails"] = []string{byID}
	want["ListPhotoDetailsByHash"] = []string{"SEARCH c USING COVERING INDEX contents_by_sha256 (sha256=? AND collection_id=?)", "SEARCH p " + byID}
	want["ListContentOwners"] = []string{"contents_by_sha256 (sha256=?)"}
	want["DeletePhotoPositions"], want["DeletePhotoDetails"] = []string{}, []string{}
	// The photos by month, from the end of the index, without sorting.
	const inMonth = "photos_by_month (collection_id=? AND month=? AND tape_id=?"
	maps.Copy(want, map[string][]string{
		"ListPhotoMonths":       {"SEARCH photo_months USING PRIMARY KEY (collection_id=?)"},
		"ListMonthsOnTapes":     {"SCAN photo_months"}, // a row for each month, not for each photo
		"ListMonthsOnTape":      {"SCAN photo_months"},
		"ListPhotoMonthSamples": {"SEARCH m USING PRIMARY KEY (collection_id=?)", "SEARCH p USING INDEX " + inMonth + ")"},
		"ListPhotosOfMonth":     {"SEARCH p USING INDEX " + inMonth + " AND taken<?)", "SEARCH f " + byID},
		"ListPhotosByFile":      {"SEARCH f USING INTEGER PRIMARY KEY (rowid>? AND rowid<?)", "SEARCH p " + byID},
		"ListPhotosOnTapes":     {"SEARCH photos USING INTEGER PRIMARY KEY (rowid>?)"},
		"ListPicturesOfFiles":   {"SEARCH f " + byID, "SEARCH p " + byID},
		"ListHashes":            {byID},
		// What store.addPhotos asks.
		"AnyPhotoChange": {}, "ForgetPhotoChanges": {},
		"ListPhotoChanges":      {"SEARCH x USING INTEGER PRIMARY KEY (rowid>?)", "SEARCH f " + byID, "SEARCH c " + byID},
		"ListPhotoRows":         {byID},
		"ListFilesOfVolume":     {"SEARCH f " + byID, "job_items_by_item (item=? AND job=?)", "SEARCH p " + byID},
		"DeletePhoto":           {byID},
		"ListReadableDirect":    {"tape_files_by_content (content_id=?)"},
		"ListReadablePacked":    {"pack_members_by_content (content_id=?)", "tape_files_by_pack (pack_id=?)"},
		"ListNamesWithContents": {"files_by_content (content_id=?)"},
		"ListTakenOf":           {byID},
	})
	// The check of a tape.
	maps.Copy(want, map[string][]string{
		"ListToCheck":           {"tape_files_by_position (tape_id=? AND (partition,start_block)>(?,?))", "SEARCH c " + byID, "SEARCH u USING PRIMARY KEY (tape_file=?)"},
		"SumToCheck":            {"tape_files_by_position (tape_id=?)", "PRIMARY KEY (pack_id=?)"},
		"WasReadBack":           {"tape_files_by_position (tape_id=?)"}, // it stops at the first one that was
		"LearnedSince":          {"tape_files_by_position (tape_id=?)"}, // only for a closed tape that was not unmounted
		"DeleteUnreadableFiles": {"PRIMARY KEY (tape_file=?)"},
		"GetTapeReading":        {byID},
		"DeleteTapeReading":     {byID},
		"ListTapeReadings":      {"unreadable_files_by_tape (tape_id=?)", "SEARCH t " + byID}, // one row for each tape
		"SumBeforeUnreadable":   {"SEARCH r " + byID, "unreadable_files_by_tape (tape_id=?)", "SEARCH t " + byID, "tape_files_by_position (tape_id=?)"},
		"ListUnreadableFiles":   {"unreadable_files_by_tape (tape_id=? AND tape_file>?)", "SEARCH t " + byID, "PRIMARY KEY (pack_id=? AND offset=?)"},
	})
	// The rebuild of a volume. Each one reads only the list of one tape, or less.
	const listOf, ofPack = "PRIMARY KEY (tape_id=?)", "missing_files_by_file (tape_file=? AND tape_id=?)"
	maps.Copy(want, map[string][]string{
		"ListMissingFiles":           {"SEARCH u USING PRIMARY KEY (tape_id=? AND tape_file>?)", "SEARCH t " + byID, "PRIMARY KEY (pack_id=? AND offset=?)", "PRIMARY KEY (tape_file=? AND offset=?)"},
		"ListFilesOnNASWithContents": {"SCAN one VIRTUAL TABLE", "SEARCH f " + byID, "files_by_content (content_id=? AND nas=?)"},
		"SumMissingFiles":            {listOf, "SEARCH t " + byID, "PRIMARY KEY (pack_id=? AND offset=?)", "SEARCH c " + byID},
		"CountMissingInPack":         {ofPack},
		"SetMissingState":            {"PRIMARY KEY (tape_id=? AND tape_file=? AND offset=?)"},
		"ChangeMissingState":         {ofPack},
		"DeleteOwnMissingFiles":      {listOf}, "ResetMissingFiles": {listOf}, "DeleteFoundMissingFiles": {listOf}, "MoveMissingFiles": {listOf}, "DeleteMissingFiles": {listOf},
		"ListNotMoved":   {"SEARCH t USING INDEX tape_files_by_position (tape_id=?)", "SEARCH x USING INDEX tape_files_by_position (tape_id=?)", "PRIMARY KEY (pack_id=?)", listOf},
		"CountOnlyThere": {"SEARCH t USING INDEX tape_files_by_position (tape_id=?)", "SEARCH x USING INDEX tape_files_by_position (tape_id=?)", "PRIMARY KEY (pack_id=?)"},
		"SumOnOlder":     {"SCAN one VIRTUAL TABLE", "SEARCH t USING INDEX tape_files_by_position (tape_id=?)", "SEARCH x USING INDEX tape_files_by_position (tape_id=?)", "PRIMARY KEY (pack_id=?)", listOf},
		"SumOnlyBeside": {"SCAN one VIRTUAL TABLE", "SEARCH t USING INDEX tape_files_by_position (tape_id=?)", "SEARCH x USING INDEX tape_files_by_pack (pack_id=?)", "SEARCH m USING PRIMARY KEY (pack_id=?)",
			"SEARCH x USING INDEX tape_files_by_content (content_id=?)", "SEARCH n USING COVERING INDEX pack_members_by_content (content_id=?)", "missing_files_for_good (tape_id=?)"},
		"ListSeveralVersions": {"SCAN one VIRTUAL TABLE", "SEARCH t USING INDEX tape_files_by_position (tape_id=?)", "SEARCH u USING PRIMARY KEY (tape_id=?)", "SEARCH t " + byID, "SEARCH f " + byID,
			"SEARCH c " + byID, "SEARCH v EXISTS USING PRIMARY KEY (file_id=?)", "past_versions_by_content (content_id=? AND file_id=?)"},
		"CountMissingFiles":   {"COVERING INDEX missing_files_for_good"},
		"FindFileWithContent": {"tape_files_by_content (content_id=? AND file_id>?)", "pack_members_by_content (content_id=?)"},
		// It begins with what is unreadable on a few tapes, and never reads the list of a whole tape.
		"ListTapesWithUnreadable": {"unreadable_files_by_tape (tape_id=?)"},
		"CountLeftUnreadable": {"SCAN one VIRTUAL TABLE", "unreadable_files_by_tape (tape_id=?)", "SEARCH t " + byID, "files_by_content (content_id=? AND nas=?)",
			"SEARCH x USING INDEX tape_files_by_content (content_id=?)", "pack_members_by_content (content_id=?)", "SEARCH x USING INDEX tape_files_by_pack (pack_id=?)", "SEARCH b USING PRIMARY KEY (tape_file=?"},
		"CountMissingOnTapes":      {listOf, "tape_files_by_content (content_id=?)", "pack_members_by_content (content_id=?)", "tape_files_by_pack (pack_id=?)"},
		"DeleteMissingThatIsThere": {listOf, "tape_files_by_content (content_id=?)", "pack_members_by_content (content_id=?)", "tape_files_by_pack (pack_id=?)"},
		"CountFilesOnTape":         {"tape_files_by_position (tape_id=?)", "PRIMARY KEY (pack_id=?)"},
		"GetPack":                  {byID},
	})
	// All of them look for every file of one tape, on the NAS and on the other tapes.
	elsewhere := []string{"tape_files_by_position (tape_id=?)", "files_by_content (content_id=?)", "tape_files_by_content (content_id=?)", "tape_files_by_pack (pack_id=?)", "pack_members_by_content (content_id=?)"}
	want["SumElsewhere"], want["ListNowhereElse"] = elsewhere, elsewhere
	want["ListVersionsOfContent"] = []string{"files_by_content (content_id=?)", "past_versions_by_content (content_id=?)"}
	want["SumNotSeen"] = []string{"dirs_by_name (parent_id=?)", "tape_files_by_position (tape_id=?)", "PRIMARY KEY (pack_id=?)", "files_by_content (content_id=? AND nas=?)"}
	want["GetCollectionOfTape"] = []string{"SEARCH t " + byID, "SEARCH v " + byID}
	want["SumOnlyOn"] = append([]string{"dirs_by_name (parent_id=?)"}, elsewhere...)
	want["CountNowhereBut"] = append([]string{"SCAN one VIRTUAL TABLE"}, elsewhere...)
	want["SumUnreadableElsewhere"] = append([]string{"unreadable_files_by_tape (tape_id=?)", "PRIMARY KEY (pack_id=? AND offset=?)"}, elsewhere[1:]...)
	want["SumOnTape"] = []string{"tape_files_by_position (tape_id=?)", "PRIMARY KEY (pack_id=?)", "PRIMARY KEY (tape_file=? AND offset=?)"}
	// The summaries. The view is read through the table of its entries.
	const ofRun = "summary_entries_by_path (collection_id=? AND run=?"
	onTape := []string{"PRIMARY KEY (file_id=?)", "tape_files_by_content (content_id=?)", "pack_members_by_content (content_id=?)", "tape_files_by_pack (pack_id=?)"}
	maps.Copy(want, map[string][]string{
		"GetSummary": {byID}, "DeleteSummary": {byID}, "SetSummaryKept": {byID}, "ListSummaries": {}, "SumSummaryTexts": {},
		"GetLastSummaryRun":       {"summary_entries_by_path (collection_id=?"},
		"ListSummaryEntriesNotIn": {ofRun + " AND path>?)", ofRun + " AND path=?)"},
		"SetSummaryEntryKept":     {byID}, "DeleteSummaryEntry": {byID},
		"DeleteOtherSummaryRuns":      {byID, "summary_entries_by_path (collection_id=? AND run<?)", "summary_entries_by_path (collection_id=? AND run>?)"},
		"CountSummaryEntries":         {ofRun + ")"},
		"ListSummaryEntryPaths":       {ofRun + " AND path>?)"},
		"ListCurrentSummaries":        {"SEARCH s " + byID, ofRun + " AND path>?)"},
		"ListCurrentPictures":         {"SEARCH s " + byID, ofRun + " AND path>?)"},
		"ListPicturesOfRun":           {ofRun + " AND path>?)"},
		"ListFilesBelow":              {byID},
		"FindCurrentSummary":          {"SEARCH s " + byID, ofRun + " AND path=?)"},
		"ListCurrentSummariesOfGroup": {"SEARCH s " + byID, "summary_entries_by_group (collection_id=? AND run=? AND group_key=?)"},
		"FileIsOnTape":                append([]string{"SEARCH f " + byID}, onTape...),
		"FindFileOnTapeBelow":         append([]string{"dirs_by_name (parent_id=?)", "files_by_name (dir_id=?)"}, onTape...),
		"ListFilesOddlyNamed":         {"files_by_name (dir_id=?)"},
		"ListDirsOddlyNamed":          {"dirs_by_name (parent_id=?)"},
		"ListPresentItems":            {"SEARCH items USING INTEGER PRIMARY KEY (rowid>?)"},
		"GetFileTime":                 {"files_by_name (dir_id=? AND name=?)"},
		"GetLastFileTimeBelow":        {"dirs_by_name (parent_id=?)", "files_by_name (dir_id=?)"},
		"ListTapesBelow":              append([]string{"dirs_by_name (parent_id=?)", "files_by_name (dir_id=?)"}, onTape...),
		// It begins with the files of the tape, of which it reads only the first.
		"FindSummaryEntryNearTape": {"tape_files_by_position (tape_id=?)", "SEARCH m USING PRIMARY KEY (pack_id=?)", "SEARCH f " + byID, "SEARCH d " + byID,
			"summary_entries_by_file (file_id=?)", "summary_entries_by_dir (dir_id=?)"},
		// For an insert: everything on one tape, and a title by the index of each item.
		"ListItemsOnTape": {"tape_files_by_position (tape_id=?)", "SEARCH f " + byID, "SEARCH p " + byID, "SEARCH i " + byID,
			"files_by_name (dir_id=? AND name=?)", "summary_entries_by_dir (dir_id=?)", "summary_entries_by_file (file_id=?)"},
		// The search in the summaries.
		"FindSameSummaryText": {ofRun + " AND path=?)"}, "SetSummaryText": {byID},
		"GetNextSummaryText":       {"SEARCH summary_entries USING COVERING INDEX summary_entries_by_search"},
		"ListSummariesWithoutText": {"summary_entries_by_search (search_id=?)"},
		"HasSummariesWithoutText":  {"summary_entries_by_search (search_id=?)"},
		"CountDifferentTexts":      {"SCAN summary_entries USING COVERING INDEX summary_entries_by_search"},
		"CountChanges":             {},
		"CountSummaryTexts":        {"SCAN summary_search VIRTUAL TABLE INDEX 0:M1"},
		"FindSummaries":            {"SCAN s VIRTUAL TABLE INDEX 64:M1>", "summary_entries_by_search (search_id=?)"},
		"FindSummariesByPath":      {"SCAN s VIRTUAL TABLE INDEX 0:M1", "summary_entries_by_search (search_id=?)"},
		"FindSummariesByTitle":     {"SCAN s VIRTUAL TABLE INDEX 0:M1", "summary_entries_by_search (search_id=?)"},
		"ListSummariesByTitle":     {"summary_entries_by_title (collection_id=? AND run=? AND title_key>?)"},
		"GetSummaryState":          {"dirs_roots (collection_id=?)", "SEARCH s"},
		"ListTapeStates":           {"SEARCH t USING PRIMARY KEY (dir_id=?)", "tape_files_unverified (tape_id=?)"},
		"DeleteTapeSummary":        {byID}, "GetTapeSummary": {byID},
	})
	s := mustOpen(t, t.TempDir(), nil)
	queries := generated(t, "catalog")
	for _, file := range []string{"changes", "manifest", "filemeta", "files", "search", "recovery", "photos", "summaries", "summary_search", "check", "missing"} {
		maps.Copy(queries, generated(t, file))
	}
	for name, query := range queries {
		if strings.Contains(query, "\nINSERT ") {
			// An insert looks for nothing, except the rows that its foreign keys and
			// triggers name. The plan also has the search for rows that refer to the
			// new one, which SQLite only runs when a key is violated.
			continue
		}
		steps := plan(t, s, query)
		indexes, ok := want[name]
		if !ok {
			t.Errorf("%s has no line in this test. Its plan:\n%s", name, strings.Join(steps, "\n"))
		}
		delete(want, name)
		for _, index := range indexes {
			if !slices.ContainsFunc(steps, func(step string) bool { return strings.Contains(step, index) }) {
				t.Errorf("%s does not use %s:\n%s", name, index, strings.Join(steps, "\n"))
			}
		}
		if step := scan(steps); step != "" && !rare[name] && !first[name] {
			t.Errorf("%s: %s", name, step)
		}
		if slices.ContainsFunc(steps, func(step string) bool { return strings.Contains(step, "TEMP B-TREE") }) && !sorts[name] {
			t.Errorf("%s sorts:\n%s", name, strings.Join(steps, "\n"))
		}
	}
	for name := range want {
		t.Errorf("there is no query %s", name)
	}
}

// A choice for a million items is a few statements. They read what they change, the folders
// above and the folders below, and nothing else.
func TestChoicePlans(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	if _, err := s.writer.ExecContext(t.Context(), makeMoving); err != nil {
		t.Fatal(err)
	}
	for _, query := range slices.Concat([]string{chooseBelow, chooseByID, chooseIdle, itemsBelow}, chooseQueries) {
		if step := scan(plan(t, s, query)); step != "" {
			t.Errorf("%s in\n%s", step, query)
		}
	}
}

// Every list of files asks which job writes an item.
func TestJobItemsPlans(t *testing.T) {
	s, queries := mustOpen(t, t.TempDir(), nil), generated(t, "jobs")
	for name, indexes := range map[string][]string{
		"ListJobItems":       {"PRIMARY KEY (job=? AND n>?)"},
		"DeleteJobItems":     {"PRIMARY KEY (job=?)"},
		"ListJobsWithItems":  {"job_items_by_item (item=?)", "USING INTEGER PRIMARY KEY (rowid=?)"},
		"ListItemsInWriting": {"jobs_unfinished", "PRIMARY KEY (job=?)", "USING INTEGER PRIMARY KEY (rowid=?)"},
	} {
		steps := plan(t, s, queries[name])
		for _, index := range indexes {
			if !slices.ContainsFunc(steps, func(step string) bool { return strings.Contains(step, index) }) {
				t.Errorf("%s does not use %s:\n%s", name, index, strings.Join(steps, "\n"))
			}
		}
	}
}

// The plan of a restore looks at every file of a folder, if a damaged tape has something of it.
func TestRestorePlans(t *testing.T) {
	s, queries := mustOpen(t, t.TempDir(), nil), generated(t, "restore")
	for name, indexes := range map[string][]string{
		"SumRestBelow": {"dirs_by_name (parent_id=?)", "files_by_name (dir_id=?)", "SEARCH v USING PRIMARY KEY (file_id=?)", "tape_files_by_content (content_id=?)",
			"pack_members_by_content (content_id=?)", "tape_files_by_pack (pack_id=?)"},
		"ListRestoreFilesOn": {"PRIMARY KEY (job=? AND n>?)", "restore_reads_by_file (job=? AND n=?"},
	} {
		steps := plan(t, s, queries[name])
		for _, index := range indexes {
			if !slices.ContainsFunc(steps, func(step string) bool { return strings.Contains(step, index) }) {
				t.Errorf("%s does not use %s:\n%s", name, index, strings.Join(steps, "\n"))
			}
		}
		for _, table := range []string{"files", "tape_files", "pack_members", "contents", "dirs", "past_versions"} {
			if slices.ContainsFunc(steps, func(step string) bool { return strings.HasPrefix(step, "SCAN "+table) }) {
				t.Errorf("%s reads all of %s:\n%s", name, table, strings.Join(steps, "\n"))
			}
		}
	}
}

// Overview asks every second, also while a tape has a million files that were not read back.
// So the query must look for one of them for each tape and must not list them.
func TestUnverifiedTapesPlan(t *testing.T) {
	steps := plan(t, mustOpen(t, t.TempDir(), nil), generated(t, "places")["ListUnverifiedTapes"])
	if len(steps) != 2 || !strings.HasPrefix(steps[0], "SCAN tapes") || !strings.Contains(steps[1], "SEARCH tape_files EXISTS USING INDEX tape_files_unverified") {
		t.Errorf("the plan is\n%s", strings.Join(steps, "\n"))
	}
}

// EXPLAIN QUERY PLAN leaves triggers out, so this looks at their statements one
// by one. They may sort, because they sort only the files of one change.
func TestCatalogTriggerPlans(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	rows, err := s.writer.QueryContext(t.Context(), "SELECT name, sql FROM sqlite_schema WHERE type = 'trigger'")
	if err != nil {
		t.Fatal(err)
	}
	triggers := map[string]string{}
	for rows.Next() {
		var name, text string
		if err := rows.Scan(&name, &text); err != nil {
			t.Fatal(err)
		}
		triggers[name] = text
	}
	if err := rows.Close(); err != nil || len(triggers) == 0 {
		t.Fatalf("%d triggers, error %v", len(triggers), err)
	}
	row := regexp.MustCompile(`\b(NEW|OLD)\.\w+`)
	for name, text := range triggers {
		_, body, _ := strings.Cut(text, " BEGIN\n")
		for statement := range strings.SplitSeq(strings.TrimSuffix(body, "END"), ";\n") {
			if strings.Contains(statement, "RAISE(") || strings.TrimSpace(statement) == "" {
				continue
			}
			if step := scan(plan(t, s, row.ReplaceAllString(statement, "?"))); step != "" {
				t.Errorf("trigger %s: %s in\n%s", name, step, statement)
			}
		}
	}
	// It must not go through all files that are gone for each content on a tape.
	body, _, _ := strings.Cut(triggers["contents_archived_gone"], "\nEND")
	_, body, _ = strings.Cut(body, " BEGIN\n")
	if steps := plan(t, s, row.ReplaceAllString(body, "?")); !slices.ContainsFunc(steps, func(step string) bool { return strings.Contains(step, "files_by_content (content_id=?)") }) {
		t.Errorf("contents_archived_gone does not use files_by_content:\n%s", strings.Join(steps, "\n"))
	}
	// Each change of a file looks whether a moved one has the content, also among many equal files.
	_, body, _ = strings.Cut(triggers["count_moved_files_of"], " BEGIN\n")
	body, _, _ = strings.Cut(body, ";\nEND")
	if steps := plan(t, s, row.ReplaceAllString(body, "?")); !slices.ContainsFunc(steps, func(step string) bool { return strings.Contains(step, "files_by_content (content_id=? AND nas=?)") }) {
		t.Errorf("count_moved_files_of does not use files_by_content with the status:\n%s", strings.Join(steps, "\n"))
	}
	for _, query := range totalsQueries {
		if step := scan(plan(t, s, query)); step != "" {
			t.Errorf("%s in\n%s", step, query)
		}
	}
}
