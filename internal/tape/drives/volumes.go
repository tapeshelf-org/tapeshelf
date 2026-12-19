package drives

// Volumes returns the UUIDs of the LTFS volumes in the drives. A drive that was not
// asked since somebody has changed its tape has the one from before.
func (r *Registry) Volumes() []string {
	var uuids []string
	for _, d := range r.list() {
		if d.Loaded != nil && d.Loaded.Cartridge.Volume.UUID != "" {
			uuids = append(uuids, d.Loaded.Cartridge.Volume.UUID)
		}
	}
	return uuids
}
