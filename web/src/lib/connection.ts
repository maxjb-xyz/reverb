import { create } from 'zustand'

interface Connection {
  /** False while the server can't be reached. */
  online: boolean
}

/** Whether the server is reachable, from the browser and the service worker. */
export const useConnection = create<Connection>(() => ({
  online: typeof navigator === 'undefined' || navigator.onLine !== false,
}))

/** Register the service worker (production builds) and follow the connection. */
export function startConnection(production: boolean): void {
  const set = (online: boolean) => {
    if (useConnection.getState().online !== online) useConnection.setState({ online })
  }
  window.addEventListener('online', () => set(true))
  window.addEventListener('offline', () => set(false))
  const sw = navigator.serviceWorker
  if (!sw) return
  sw.addEventListener('message', (e: MessageEvent<{ type?: string; reachable?: boolean }>) => {
    if (e.data?.type === 'server-reachable') set(e.data.reachable === true)
  })
  if (production) {
    sw.register('/sw.js').catch((err: unknown) => console.warn('service worker:', err))
  }
}
