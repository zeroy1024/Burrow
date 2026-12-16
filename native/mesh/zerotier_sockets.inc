// Built into libzt's Sockets.cpp so the address state and errno use the same
// lwIP ABI as the node. An assigned IPv6 address can still be tentative.
#include "lwip/netif.h"
#include "lwip/tcpip.h"

extern "C" ZTS_API int burrow_zt_address_ready(unsigned family, const unsigned char* bytes) {
    int ready = 0;
    LOCK_TCPIP_CORE();
    struct netif* iface;
    NETIF_FOREACH(iface) {
        if (!netif_is_up(iface) || !netif_is_link_up(iface)) {
            continue;
        }
        if (family == ZTS_AF_INET && !memcmp(&netif_ip4_addr(iface)->addr, bytes, 4)) {
            ready = 1;
        }
        if (family == ZTS_AF_INET6) {
            for (int i = 0; i < LWIP_IPV6_NUM_ADDRESSES; ++i) {
                if (ip6_addr_isvalid(netif_ip6_addr_state(iface, i)) &&
                    !memcmp(netif_ip6_addr(iface, i)->addr, bytes, 16)) {
                    ready = 1;
                }
            }
        }
    }
    UNLOCK_TCPIP_CORE();
    return ready;
}

extern "C" ZTS_API int burrow_zt_connect(int fd, const struct zts_sockaddr* address, zts_socklen_t len) {
    int rc = zts_bsd_connect(fd, address, len);
    if (rc == 0) {
        return 0;
    }
    return rc == ZTS_ERR_SOCKET && zts_errno == ZTS_EINPROGRESS ? 1 : -1;
}
