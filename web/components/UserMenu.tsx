import { useAuth } from '../lib/auth';

export function UserMenu() {
  const { user, logout, status, error, authDisabled } = useAuth();

  return (
    <div
      style={{
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'space-between',
        gap: '1rem',
      }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: '0.75rem' }}>
        {user?.avatar ? (
          /* eslint-disable-next-line @next/next/no-img-element */
          <img
            src={user.avatar}
            alt={`${user.name} avatar`}
            style={{ borderRadius: '999px', width: 36, height: 36 }}
          />
        ) : null}
        <div>
          <strong>{user?.name || 'Signed in user'}</strong>
          <div style={{ color: '#666', fontSize: '0.85rem' }}>{user?.email}</div>
        </div>
      </div>
      {authDisabled ? (
        <span style={{ color: '#666', fontSize: '0.85rem' }}>Authentication disabled</span>
      ) : (
        <button
          onClick={async () => {
            try {
              await logout();
            } catch {
              // auth state already updated, error is displayed inline
            }
          }}
          type="button"
          disabled={status === 'loading'}
        >
          Logout
        </button>
      )}
      {error ? <div style={{ color: 'darkred' }}>{error}</div> : null}
    </div>
  );
}
