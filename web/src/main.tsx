import { QueryCache, QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { StrictMode } from "react"
import { createRoot } from "react-dom/client"
import { BrowserRouter, Navigate, Route, Routes } from "react-router"

import "./index.css"
import { AppLayout } from "@/components/app-layout"
import { AuthGate } from "@/components/auth-gate"
import { ConfirmProvider } from "@/components/confirm-dialog"
import { ThemeProvider } from "@/components/theme-provider"
import { TooltipProvider } from "@/components/ui/tooltip"
import { ApiError } from "@/lib/api"
import { navItems } from "@/lib/navigation"
import { redirects } from "@/lib/redirects"
import { RequireAccess } from "@/components/require-access"
import { RedirectTo } from "@/components/redirect-to"
import { WriteGate } from "@/components/page"
import { FlowExplorerPage } from "@/pages/flow-explorer-page"
import { DevicePage, LocalHostPage } from "@/pages/host-pages"
import { LocalHostsPage } from "@/pages/devices-page"
import { LogsPage } from "@/pages/logs-page"
import { SystemLogsPage } from "@/pages/system-logs-page"
import { MikroTikGuidePage } from "@/pages/mikrotik-guide-page"
import { ClassificationGuidePage } from "@/pages/classification-guide-page"
import { NotificationsPage } from "@/pages/notifications-page"
import { OverviewPage } from "@/pages/overview-page"
import { NotFoundPage, PlaceholderPage } from "@/pages/placeholder-page"
import { RemoteIPPage } from "@/pages/remote-pages"
import { RemoteIPsPage } from "@/pages/remote-ips-page"
import { DNSDomainPage, DNSPage } from "@/pages/dns-pages"
import { SourcesPage } from "@/pages/sources-page"
import { SNMPDevicePage } from "@/pages/snmp-pages"
import { AuditSettings, StoresSettings, GeoIPCard, SettingsLayout, SSOSettings, UsersSettings } from "@/pages/settings-page"
import { ProfilePage } from "@/pages/profile-page"
import { InternetLineCard, LocalNetworksCard, PublicURLCard, RetentionCard } from "@/components/collection-settings"
import { ServiceNamesCard } from "@/components/service-names-card"

/** Screens that exist; every other navigation item shows a placeholder. */
const screens: Record<string, React.ReactNode> = {
  "/": <OverviewPage />,
  "/sources": <SourcesPage />,
  "/hosts": <LocalHostsPage />,
  "/flows": <FlowExplorerPage />,
  "/logs": <LogsPage />,
  "/system-logs": <SystemLogsPage />,
  "/remote": <RemoteIPsPage />,
  "/dns": <DNSPage />,
}

const queryClient: QueryClient = new QueryClient({
  defaultOptions: { queries: { staleTime: 10_000, retry: 1 } },
  // A 401 from any query means the session ended: re-check it, which shows the login page.
  queryCache: new QueryCache({
    onError: (error) => {
      if (error instanceof ApiError && error.status === 401) {
        void queryClient.invalidateQueries({ queryKey: ["session"] })
        void queryClient.invalidateQueries({ queryKey: ["setup"] })
      }
    },
  }),
})

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ThemeProvider>
      <QueryClientProvider client={queryClient}>
        <TooltipProvider>
          <AuthGate>
            <BrowserRouter>
              <ConfirmProvider>
                <Routes>
                  <Route element={<AppLayout />}>
                    <Route element={<RequireAccess />}>
                      {navItems
                        .filter((item) => item.path !== "/settings" && item.path !== "/notifications")
                        .map((item) => (
                          <Route
                            key={item.path}
                            path={item.path}
                            element={screens[item.path] ?? <PlaceholderPage item={item} />}
                          />
                        ))}
                      {redirects.map((r) => (
                        <Route key={r.from} path={r.from} element={<RedirectTo />} />
                      ))}
                      <Route path="/notifications" element={<Navigate to="/notifications/channels" replace />} />
                      <Route path="/notifications/:tab" element={<NotificationsPage />} />
                      <Route path="/settings" element={<SettingsLayout />}>
                        <Route index element={<Navigate to="local-networks" replace />} />
                        <Route path="local-networks" element={<WriteGate permission="settings:write"><LocalNetworksCard /></WriteGate>} />
                        <Route path="internet-line" element={<WriteGate permission="settings:write"><InternetLineCard /></WriteGate>} />
                        <Route path="public-url" element={<WriteGate permission="settings:write"><PublicURLCard /></WriteGate>} />
                        <Route path="service-names"element={<WriteGate permission="labels:write"><ServiceNamesCard /></WriteGate>} />
                        <Route path="retention" element={<WriteGate permission="settings:write"><RetentionCard /></WriteGate>} />
                        <Route path="stores" element={<StoresSettings />} />
                        <Route path="geoip" element={<WriteGate permission="settings:write"><GeoIPCard /></WriteGate>} />
                        <Route path="users" element={<UsersSettings />} />
                        <Route path="sso" element={<SSOSettings />} />
                        <Route path="audit" element={<AuditSettings />} />
                      </Route>
                      <Route path="/profile" element={<ProfilePage />} />
                      <Route path="/hosts/*" element={<LocalHostPage />} />
                      <Route path="/devices/:mac" element={<DevicePage />} />
                      <Route path="/remote/:ip" element={<RemoteIPPage />} />
                      <Route path="/dns/:domain" element={<DNSDomainPage />} />
                      <Route path="/snmp/:id" element={<SNMPDevicePage />} />
                      <Route path="/guide/mikrotik" element={<MikroTikGuidePage />} />
                      <Route path="/guide/classification" element={<ClassificationGuidePage />} />
                    </Route>
                    <Route path="*" element={<NotFoundPage />} />
                  </Route>
                </Routes>
              </ConfirmProvider>
            </BrowserRouter>
          </AuthGate>
        </TooltipProvider>
      </QueryClientProvider>
    </ThemeProvider>
  </StrictMode>,
)
