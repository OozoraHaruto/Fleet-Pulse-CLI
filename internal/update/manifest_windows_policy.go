package update

import (
	"encoding/binary"
	"fmt"
)

type windowsDACLACE struct {
	aceType uint8
	flags   uint8
	mask    uint32
	sid     []byte
}

const (
	windowsAccessAllowedACEType               = 0
	windowsAccessDeniedACEType                = 1
	windowsAccessAllowedObjectACEType         = 5
	windowsAccessDeniedObjectACEType          = 6
	windowsAccessAllowedCallbackACEType       = 9
	windowsAccessDeniedCallbackACEType        = 10
	windowsAccessAllowedCallbackObjectACEType = 11
	windowsAccessDeniedCallbackObjectACEType  = 12
)

const windowsDACLWriteRights uint32 = 0x00000002 | 0x00000004 | 0x00000010 | 0x00000040 | 0x00000100 | 0x00010000 | 0x00040000 | 0x00080000 | 0x02000000 | 0x40000000 | 0x10000000

func parseWindowsDACLACE(record []byte) (windowsDACLACE, error) {
	if len(record) < 4 {
		return windowsDACLACE{}, fmt.Errorf("DACL ACE header is truncated")
	}
	size := int(binary.LittleEndian.Uint16(record[2:4]))
	if size != len(record) {
		return windowsDACLACE{}, fmt.Errorf("DACL ACE size %d does not match record size %d", size, len(record))
	}
	ace := windowsDACLACE{aceType: record[0], flags: record[1]}
	switch ace.aceType {
	case windowsAccessAllowedACEType, windowsAccessDeniedACEType:
		if size < 20 {
			return windowsDACLACE{}, fmt.Errorf("DACL ACE is truncated")
		}
		ace.mask = binary.LittleEndian.Uint32(record[4:8])
		ace.sid = append([]byte(nil), record[8:]...)
		return ace, nil
	case windowsAccessAllowedObjectACEType, windowsAccessDeniedObjectACEType, windowsAccessAllowedCallbackACEType, windowsAccessDeniedCallbackACEType, windowsAccessAllowedCallbackObjectACEType, windowsAccessDeniedCallbackObjectACEType:
		if size < 8 {
			return windowsDACLACE{}, fmt.Errorf("DACL ACE is truncated")
		}
		ace.mask = binary.LittleEndian.Uint32(record[4:8])
		return ace, nil
	default:
		return ace, nil
	}
}

func validateWindowsManifestParentDACL(aces []windowsDACLACE, trusted []bool) error {
	if len(aces) != len(trusted) {
		return fmt.Errorf("DACL principal decisions do not match ACE count")
	}
	for index, ace := range aces {
		if err := validateWindowsDACLACE(ace, trusted[index]); err != nil {
			return err
		}
	}
	return nil
}

func validateWindowsDACLACE(ace windowsDACLACE, trusted bool) error {
	switch ace.aceType {
	case windowsAccessAllowedACEType:
		if !trusted && ace.mask&windowsDACLWriteRights != 0 {
			return fmt.Errorf("DACL grants write access to another principal")
		}
		return nil
	case windowsAccessDeniedACEType:
		return nil
	default:
		return fmt.Errorf("DACL contains unsupported ACE type %d", ace.aceType)
	}
}
