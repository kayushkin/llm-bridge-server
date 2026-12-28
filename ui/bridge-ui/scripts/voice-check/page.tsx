// The whole bridge page over the check's own fake servers (fakeServers.mjs).
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import { Bridge, BridgeThemeProvider, ShellBrand } from '../../src/index'
import '../../theme.css'
import '../../styles.css'
import '../../zine.css'

createRoot(document.getElementById('root')!).render(
  <BrowserRouter>
    <BridgeThemeProvider storageKey="voice-check-theme">
      <Bridge
        fetch={(...call: Parameters<typeof fetch>) => fetch(...call)}
        basePath="/api/bridge"
        voiceBasePath={new URLSearchParams(location.search).has('without-voice') ? undefined : '/api/voice'}
        navStart={<ShellBrand name="Voice check" mark="🎙" />}
      />
    </BridgeThemeProvider>
  </BrowserRouter>,
)
