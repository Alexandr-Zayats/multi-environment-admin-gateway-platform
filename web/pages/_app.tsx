import type { AppProps } from 'next/app';
import '../styles.css';
import { AppShell } from '../components/AppShell';
import { AuthProvider } from '../lib/auth';
import { AppQueryProvider } from '../lib/queryClient';
import { RealtimeProvider } from '../lib/realtime';

function App({ Component, pageProps }: AppProps) {
  return (
    <AppShell>
      <AppQueryProvider>
        <AuthProvider>
          <RealtimeProvider>
            <Component {...pageProps} />
          </RealtimeProvider>
        </AuthProvider>
      </AppQueryProvider>
    </AppShell>
  );
}

export default App;
