package browsercookie

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"time"
)

type Result struct {
	Cookie string
	Status string
}

// Query names the cookies to read for one site. Hosts match the stored host
// exactly; Domains also match every subdomain.
type Query struct {
	Hosts   []string
	Domains []string
	Names   []string

	// UniqueRootValues limits Firefox to unpartitioned, non-isolated cookies for
	// path "/" and rejects distinct live values for the same name.
	UniqueRootValues bool
}

// where builds the row filter for a host column with bound parameters.
func (q Query) where(column string) (string, []any) {
	var hosts []string
	var args []any
	if len(q.Hosts) > 0 {
		hosts = append(hosts, column+" IN ("+placeholders(len(q.Hosts))+")")
		for _, host := range q.Hosts {
			args = append(args, host)
		}
	}
	for _, domain := range q.Domains {
		hosts = append(hosts, column+" LIKE ?")
		args = append(args, "%."+domain)
	}
	for _, name := range q.Names {
		args = append(args, name)
	}
	return "(" + strings.Join(hosts, " OR ") + ") AND name IN (" + placeholders(len(q.Names)) + ")", args
}

func placeholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

// Read returns the query's unexpired cookies from a snapshot of store as one
// Cookie header, preferring the most specific host. Chromium values are never
// decrypted: a live Chromium cookie only reports "encrypted".
func Read(ctx context.Context, store Store, query Query, now time.Time) Result {
	result := Result{Status: "signed_out"}
	err := Snapshot(ctx, store.Path, func(db *sql.DB) (queryErr error) {
		var statement string
		var args []any
		expiryCutoff := now.Unix()
		switch store.Engine {
		case Firefox:
			var version int
			if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
				return err
			}
			// Firefox schema 16 migrated expiry from seconds to milliseconds.
			if version >= 16 {
				expiryCutoff = now.UnixMilli()
			}
			var filter string
			filter, args = query.where("host")
			if query.UniqueRootValues {
				filter += ` AND path = '/'`
				if version >= 6 {
					filter += ` AND instr(originAttributes, 'partitionKey=') = 0
						AND originAttributes NOT GLOB '*[&^]firstPartyDomain=[^&]*'`
				}
				if version >= 13 {
					filter += ` AND isPartitionedAttributeSet = 0`
				}
			}
			statement = `SELECT name, value, expiry FROM moz_cookies WHERE ` + filter + ` ORDER BY length(host) DESC, expiry DESC, lastAccessed DESC`
		case Chromium:
			var filter string
			filter, args = query.where("host_key")
			statement = `SELECT name, '', expires_utc FROM cookies WHERE ` + filter + ` ORDER BY length(host_key) DESC, expires_utc DESC`
		default:
			return errors.New("browsercookie: unknown engine")
		}
		rows, err := db.QueryContext(ctx, statement, args...)
		if err != nil {
			return err
		}
		defer func() { queryErr = errors.Join(queryErr, rows.Close()) }()
		seen := map[string]string{}
		var cookies []string
		for rows.Next() {
			var name, value string
			var expiry int64
			if err := rows.Scan(&name, &value, &expiry); err != nil {
				return err
			}
			// A stored expiry of 0 is a session cookie, live until the
			// browser closes, as the Windows credential helper treats it.
			if store.Engine == Chromium && expiry != 0 {
				expiry = expiry/1000000 - 11644473600
			}
			if expiry != 0 && expiry <= expiryCutoff {
				if result.Status == "signed_out" {
					result.Status = "expired"
				}
				continue
			}
			if store.Engine == Chromium {
				result.Status = "encrypted"
				continue
			}
			if value == "" && !query.UniqueRootValues {
				continue
			}
			if first, ok := seen[name]; ok {
				if query.UniqueRootValues && first != value {
					result = Result{Status: "unreadable"}
					return nil
				}
				continue
			}
			seen[name] = value
			if value != "" {
				cookies = append(cookies, name+"="+value)
				result.Status = "signed_in"
			}
		}
		result.Cookie = strings.Join(cookies, "; ")
		return rows.Err()
	})
	if err != nil {
		result.Status = "unreadable"
		message := strings.ToLower(err.Error())
		if errors.Is(err, os.ErrPermission) || strings.Contains(message, "locked") || strings.Contains(message, "busy") || strings.Contains(message, "sharing") || strings.Contains(message, "used by another process") {
			result.Status = "locked"
		}
	}
	return result
}
