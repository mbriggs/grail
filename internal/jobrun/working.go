package jobrun

// TaskLockClass is the first key of the shared advisory lock that a PostgreSQL worker
// holds on a recurring task while its claim is uncommitted. HandleTx works in that
// transaction, so nobody else can see the claim. The second key is the end of the task's
// ID, which TaskLockID takes from a column.
const TaskLockClass = "1196573001"

// TaskLockID returns the SQL for the second key.
func TaskLockID(column string) string { return "(" + column + "&2147483647)::int" }
