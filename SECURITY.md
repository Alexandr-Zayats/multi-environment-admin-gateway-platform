# Security policy

This service sits in front of administrative interfaces and must be treated as security-sensitive infrastructure.

- Keep OIDC client secrets, cookie/CSRF secrets, Kubernetes credentials and upstream passwords in a secret manager.
- Enable HTTPS, OIDC and RBAC before exposing the gateway outside a local development environment.
- Do not commit production domains, registry credentials, access tokens or real user identities.
- Report suspected vulnerabilities privately to the repository owner rather than opening a public issue.
