#!/bin/sh
# Does what mkltfs or ltfsck does, depending on its name. PATH is the directory of
# the test, which has the recordings of package ltfs. The status 1 is how ltfsck
# reports a repair. The file "damaged" stands for a tape that needs one.
cd "$PATH"
show() {
	echo "LTFS39805W The timeout table is not configured: SCSI OP code 0x4d. Use the default timeout." >&2
	/bin/cat "testdata/$1.txt" >&2
	if [ -f "testdata/$1.stdout" ]; then /bin/cat "testdata/$1.stdout"; fi
}
case "$0 $*" in
*/mkltfs\ *) show format; /bin/rm -f damaged; exit 0 ;;
*--list-rollback-points*)
	if [ -f damaged ]; then show check-needsrepair; exit 4; fi
	show check; exit 0 ;;
esac
show repair; /bin/rm -f damaged; exit 1
