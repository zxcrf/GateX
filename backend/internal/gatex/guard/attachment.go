package guard

import "strings"

// matchAttachment reports whether any attachment matches the policy. MIME
// prefixes and extensions are compared case-insensitively; a configured
// extension may carry a leading dot or not.
//
// The guard never reads attachment bytes, so this is the whole attachment
// decision: a filename and a MIME type the caller already knows. Both sides are
// normalised here rather than at write time because the policy is edited by
// hand and a stray " .PDF " must not silently stop matching.
func matchAttachment(cfg AttachmentConfig, metas []AttachmentMeta) bool {
	if len(metas) == 0 {
		return false
	}

	prefixes := make([]string, 0, len(cfg.MIMEPrefixes))
	for _, p := range cfg.MIMEPrefixes {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			prefixes = append(prefixes, p)
		}
	}
	exts := make([]string, 0, len(cfg.Extensions))
	for _, e := range cfg.Extensions {
		e = strings.ToLower(strings.TrimSpace(e))
		e = strings.TrimPrefix(e, ".")
		if e != "" {
			exts = append(exts, e)
		}
	}
	if len(prefixes) == 0 && len(exts) == 0 {
		return false
	}

	for _, m := range metas {
		if mime := strings.ToLower(strings.TrimSpace(m.MIMEType)); mime != "" {
			for _, p := range prefixes {
				// A prefix match, not equality: "text/" has to cover
				// "text/plain; charset=utf-8" as well as "text/csv".
				if strings.HasPrefix(mime, p) {
					return true
				}
			}
		}
		if ext := attachmentExt(m.Filename); ext != "" {
			for _, e := range exts {
				if ext == e {
					return true
				}
			}
		}
	}
	return false
}

// attachmentExt returns the lower-cased extension of name without its dot.
// Only the last dot counts, so "report.tar.gz" is a gz; a name that ends with a
// dot has no extension at all.
func attachmentExt(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i < 0 || i == len(name)-1 {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(name[i+1:]), ".")
}
