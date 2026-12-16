import { Fragment } from "react"
import { NavLink, useLocation } from "react-router"

import { AreaChip } from "@/components/area-chip"
import { Logo } from "@/components/page"
import {
  Sidebar,
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarSeparator,
} from "@/components/ui/sidebar"
import { useSession } from "@/hooks/use-can"
import { ofKind, ofKinds, sourceKinds, useAttention } from "@/lib/attention"
import { navGroups, routeMeta, visibleNavItems } from "@/lib/navigation"
import { cn } from "@/lib/utils"

export function AppSidebar() {
  // Links keep the query string so the global time range survives navigation.
  const { pathname, search } = useLocation()
  const active = routeMeta(pathname).activePath
  const items = visibleNavItems(useSession()?.permissions ?? [])
  const attention = useAttention()
  const badges: Record<string, { n: number; label: (n: number) => string }> = {
    "/sources": { n: ofKinds(attention, sourceKinds).length, label: (n) => `${n} ${n === 1 ? "thing needs" : "things need"} attention` },
    "/notifications": { n: ofKind(attention, "channel-failing").length, label: (n) => `${n} failing ${n === 1 ? "Channel" : "Channels"}` },
  }

  return (
    <Sidebar collapsible="icon">
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton size="lg" asChild>
              <NavLink to="/">
                <Logo className="size-8!" />
                <span className="font-semibold">Flowmon</span>
              </NavLink>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>
      <SidebarContent>
        {navGroups.map((group, i) => {
          const groupItems = items.filter((item) => item.group === group)
          if (groupItems.length === 0) return null
          return (
        <Fragment key={group}>
        {/* Icon-only mode hides the labels; this divider keeps the groups apart. */}
        {i > 0 && <SidebarSeparator className="mx-3 hidden group-data-[collapsible=icon]:block" />}
        <SidebarGroup>
          <SidebarGroupLabel>{group}</SidebarGroupLabel>
          <SidebarGroupContent>
            <SidebarMenu>
              {/* data-area: each item's hover and highlight take its own colour, not the page's. */}
              {groupItems.map((item) => (
                <SidebarMenuItem key={item.path} data-area={item.area}>
                  <SidebarMenuButton
                    asChild
                    isActive={active === item.path}
                    tooltip={item.ready ? item.title : `${item.title} (coming soon)`}
                    className={cn(
                      "h-10 group-data-[collapsible=icon]:p-1!",
                      !item.ready && "text-muted-foreground",
                    )}
                  >
                    <NavLink to={{ pathname: item.path, search }} end>
                      <AreaChip
                        area={item.area}
                        icon={item.icon}
                        className="group-data-[collapsible=icon]:size-6 group-data-[active=true]/menu-button:bg-area group-data-[active=true]/menu-button:text-white"
                      />
                      <span>{item.title}</span>
                    </NavLink>
                  </SidebarMenuButton>
                  {!item.ready && <SidebarMenuBadge className="text-muted-foreground">Soon</SidebarMenuBadge>}
                  {(badges[item.path]?.n ?? 0) > 0 && (
                    <SidebarMenuBadge
                      aria-label={badges[item.path].label(badges[item.path].n)}
                      className="bg-warning/15 text-warning-foreground dark:bg-warning/20 peer-hover/menu-button:text-warning-foreground peer-data-active/menu-button:text-warning-foreground"
                    >
                      {badges[item.path].n}
                    </SidebarMenuBadge>
                  )}
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
        </Fragment>
          )
        })}
      </SidebarContent>
    </Sidebar>
  )
}
