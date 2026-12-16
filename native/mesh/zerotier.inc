// Compiled at the end of the pinned libzt Controls.cpp. zts_node_stop returns
// before the service thread releases its global node. Do not reuse it early.
extern "C" ZTS_API int burrow_zt_stopped() {
    ZeroTier::Mutex::Lock lock(ZeroTier::service_m);
    return ZeroTier::zts_service == nullptr;
}
