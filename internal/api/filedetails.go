package api

import "github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"

// FileDetails is what is known about a file besides its content, in JSON.
type FileDetails struct {
	Owner *FileOwner `json:"owner"`
	Mode  string     `json:"mode"`
	MIME  string     `json:"mime"`
	// Xattrs has no values. They are bytes that a program or the user has put there, and can
	// be a password or a key. A token that may read the catalog is given away for less.
	Xattrs        []Xattr `json:"xattrs"`
	XattrsLeftOut int     `json:"xattrs_left_out"`
	// PhotoDetails is empty for a file that is no photo, is in a collection of another kind,
	// or that nobody has read yet.
	PhotoDetails
}

// FileOwner is who a file belonged to, in JSON. There are no names, because the container
// does not know the users of the NAS.
type FileOwner struct {
	UID uint32 `json:"uid"`
	GID uint32 `json:"gid"`
}

// Xattr is an extended attribute in JSON.
type Xattr struct {
	Name      string `json:"name"`
	SizeBytes int    `json:"size_bytes"`
}

// toFileDetails returns nil if nothing is known.
func toFileDetails(v catalog.Version, photo *catalog.PhotoDetails) *FileDetails {
	if photo == nil && v.Owner == nil && v.Type == "" && v.Attributes.Empty() {
		return nil
	}
	d := FileDetails{MIME: v.Type, Xattrs: []Xattr{}, XattrsLeftOut: v.Attributes.LeftOut, PhotoDetails: toPhotoDetails(photo)}
	if v.Owner != nil {
		d.Owner, d.Mode = &FileOwner{v.Owner.UID, v.Owner.GID}, v.Owner.Octal()
	}
	for _, a := range v.Attributes.List {
		d.Xattrs = append(d.Xattrs, Xattr{a.Name, len(a.Value)})
	}
	return &d
}
