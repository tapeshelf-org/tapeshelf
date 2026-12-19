package scsi

import "fmt"

// TapeAlert is the number of a flag, 1 to 64.
type TapeAlert uint8

// Severity is how urgent a TapeAlert flag is.
type Severity string

const (
	Information Severity = "information"
	Warning     Severity = "warning"
	Critical    Severity = "critical"
)

// tapeAlerts has the names and types of the flags from [HP5] p. 84 to 86. 49
// and 61, which that drive does not have, are from [IBM] 6.4.18. IBM calls 14
// "Unrecoverable Snapped Tape", 25 "Host Channel Failure" and 56
// "Unrecoverable Unload Failure".
var tapeAlerts = map[TapeAlert]struct {
	name     string
	severity Severity
}{
	1:  {"Read Warning", Warning},
	2:  {"Write Warning", Warning},
	3:  {"Hard Error", Warning},
	4:  {"Media", Critical},
	5:  {"Read Failure", Critical},
	6:  {"Write Failure", Critical},
	7:  {"Media Life", Warning},
	8:  {"Not Data Grade", Warning},
	9:  {"Write-Protect", Critical},
	10: {"No Removal", Information},
	11: {"Cleaning Media", Information},
	12: {"Unsupported Format", Information},
	13: {"Recoverable Mechanical Cartridge Failure", Critical},
	14: {"Unrecoverable Mechanical Cartridge Failure", Critical},
	15: {"Memory Chip in Cartridge Failure", Warning},
	16: {"Forced Eject", Critical},
	17: {"Read-Only Format", Warning},
	18: {"Tape Directory Corrupted", Warning},
	19: {"Nearing Media Life", Information},
	20: {"Clean Now", Critical},
	21: {"Clean Periodic", Warning},
	22: {"Expired Cleaning Media", Critical},
	23: {"Invalid Cleaning Cartridge", Critical},
	24: {"Retension Requested", Warning},
	25: {"Dual-port Interface Error", Warning},
	26: {"Cooling Fan Failure", Warning},
	27: {"Power Supply Failure", Warning},
	28: {"Power Consumption", Warning},
	29: {"Drive Maintenance", Warning},
	30: {"Hardware A", Critical},
	31: {"Hardware B", Critical},
	32: {"Interface", Warning},
	33: {"Eject Media", Critical},
	34: {"Download Fault", Warning},
	35: {"Drive Humidity", Warning},
	36: {"Drive Temperature", Warning},
	37: {"Drive Voltage", Warning},
	38: {"Predictive Failure", Critical},
	39: {"Diagnostics Required", Warning},
	49: {"Diminished Native Capacity", Information},
	50: {"Lost Statistics", Warning},
	51: {"Tape Directory Invalid at Unload", Warning},
	52: {"Tape System Area Write Failure", Critical},
	53: {"Tape System Area Read Failure", Critical},
	54: {"No Start of Data", Critical},
	55: {"Loading Failure", Critical},
	56: {"Unrecoverable Load Failure", Critical},
	57: {"Automation Interface Failure", Critical},
	58: {"Firmware Failure", Warning},
	59: {"WORM Medium - Integrity Check Failed", Warning},
	60: {"WORM Medium - Overwrite Attempted", Warning},
	61: {"Encryption Policy Violation", Warning},
}

// String returns the name in the standard, such as "Clean Now".
func (a TapeAlert) String() string {
	if t, ok := tapeAlerts[a]; ok {
		return t.name
	}
	return fmt.Sprintf("TapeAlert %d", uint8(a))
}

// Severity returns how urgent the flag is. A flag without a name is a warning.
func (a TapeAlert) Severity() Severity {
	if t, ok := tapeAlerts[a]; ok {
		return t.severity
	}
	return Warning
}

// TapeAlerts returns the flags that are set, in ascending order, and leaves
// them set: it reads log page 12h, TapeAlert Response ([HP5] p. 78). A drive
// without this page returns ErrIllegalRequest.
func (d *Device) TapeAlerts() ([]TapeAlert, error) {
	params, err := d.logPage(pageTapeAlertResponse)
	if err != nil {
		return nil, err
	}
	for _, p := range params {
		if p.Code == 0 {
			if len(p.Value) != 8 {
				break
			}
			return alertsFromBits(p.Value), nil
		}
	}
	return nil, malformed("LOG SENSE page 12h", "no parameter 0000h of 8 bytes")
}

// TapeAlertsAndClear returns the flags that are set, in ascending order, from
// log page 2Eh. On an HP drive this clears them for every program ([HP5]
// p. 84). [IBM] 6.4.18 lets a flag go when its cause does, so it may be set
// again in the next answer. Do not call it while LTFS runs, which reads the same
// page after a problem ([LTFS]).
func (d *Device) TapeAlertsAndClear() ([]TapeAlert, error) {
	params, err := d.logPage(pageTapeAlert)
	if err != nil {
		return nil, err
	}
	if len(params) == 0 {
		return nil, malformed("LOG SENSE page 2Eh", "no flags")
	}
	var set []TapeAlert
	for _, p := range params {
		if p.Code < 1 || p.Code > 64 {
			continue
		}
		if v := p.Uint(); v.Known && v.N != 0 {
			set = append(set, TapeAlert(p.Code))
		}
	}
	return set, nil
}

// alertsFromBits reads a bitmap in which flag 1 is the most significant bit of
// the first byte. Log page 12h and attribute 0002h have the same layout
// ([HP5] p. 78 and 147, [IBM] 6.5.2.2).
func alertsFromBits(b []byte) []TapeAlert {
	var set []TapeAlert
	for i := range min(len(b), 8) * 8 {
		if b[i/8]&(0x80>>(i%8)) != 0 {
			set = append(set, TapeAlert(i+1))
		}
	}
	return set
}
