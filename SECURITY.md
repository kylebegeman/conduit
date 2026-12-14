# Reporting a security concern

Keep possible vulnerabilities and private data out of public issues, pull requests and build logs.

1. If GitHub offers **Report a vulnerability** on the [Security tab](https://github.com/kylebegeman/conduit/security), use it. Otherwise, [request a private contact](https://github.com/kylebegeman/conduit/issues/new?title=Private%20contact%20request&body=Please%20provide%20a%20private%20way%20to%20contact%20the%20maintainer.). That request is public. Leave out all details and attachments until the maintainer provides a private channel.
2. Privately share the affected version or commit, platform, impact and minimal steps using synthetic accounts and data. Mention any known workaround. Coordinate disclosure with the maintainer.
3. If a credential may have escaped, revoke or rotate it immediately. Follow the [rotation guide](./docs/operations.md#rotate-or-revoke) and the provider's recovery process.

Even in a private report, omit keys, tokens, OAuth callbacks, account files, raw request or response bodies, real account names, state directories and unredacted logs. Only test systems you own or have permission to test.
