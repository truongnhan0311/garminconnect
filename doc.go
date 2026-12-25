// Package garminconnect is a small, dependency-free Go client for the Garmin Connect
// Developer Program (Activity API and Health API).
//
// It covers what a server needs to integrate with Garmin:
//
//   - OAuth 2.0 with PKCE: [Client.AuthURL], [Client.Exchange], [Client.Refresh].
//   - User endpoints: [Client.UserID], [Client.Permissions], [Client.DeleteRegistration].
//   - Receiving data: [ReadPush] validates and decodes a webhook request, [ParsePush] decodes a
//     body you already read.
//   - Activity files: [Client.DownloadFile] fetches the original FIT file from a callback URL.
//
// # How data arrives
//
// Garmin delivers data to your server; you do not poll for it. With Starter access every
// summary arrives as a PUSH notification: an HTTPS POST whose JSON body already contains the
// data. Pulling by time range and historical backfill are Enterprise features and are not part
// of this package.
//
// One activity usually arrives in several notifications (summary, details, file), each with its
// own summary id. Use the Key method of each type to join them.
//
// # Security
//
// Notifications are not signed. Treat them as untrusted input:
//
//   - check the garmin-client-id header ([CheckClientID]),
//   - check the source address against Garmin's published ranges ([FromGarmin]),
//   - only accept user ids that belong to a connection you created.
//
// Never put the client secret in a mobile app or browser. The token exchange and refresh must
// run on your server.
//
// Garmin's API documentation is only available to program members; this package documents
// behaviour, not the specification.
package garminconnect
