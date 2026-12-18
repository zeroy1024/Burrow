//! Native RDP adapter. Go owns each connector and its transport.
use ironrdp_connector::{Config, Credentials, DesktopSize};
use ironrdp_pdu::{
    gcc,
    rdp::capability_sets::{MajorPlatformType, RailSupportLevel},
};

#[cfg(feature = "desktop")]
mod desktop;
#[cfg(feature = "probe")]
mod probe;

#[allow(deprecated)]
fn config() -> Config {
    Config {
        desktop_size: DesktopSize {
            width: 1280,
            height: 720,
        },
        desktop_scale_factor: 100,
        desktop_orientation: None,
        desktop_physical_size: None,
        monitor_layout: None,
        monitor_extended_layout: None,
        device_scale_factor: None,
        relative_mouse_input: false,
        // Only advertise HYBRID/HYBRID_EX. TLS upgrade is still mandatory.
        enable_credssp: true,
        enable_tls: false,
        enable_standard_rdp_security: false,
        credentials: Credentials::UsernamePassword {
            username: String::new(),
            password: String::new(),
        },
        domain: None,
        client_name: "Burrow".into(),
        // xrdp 0.9.x skips Deactivate All for legacy builds <= 419.
        client_build: 1000,
        keyboard_type: gcc::KeyboardType::IBM_ENHANCED,
        keyboard_functional_keys_count: 12,
        keyboard_subtype: 0,
        keyboard_layout: 0x409,
        ime_file_name: String::new(),
        connection_type: gcc::ConnectionType::Lan,
        bitmap: None,
        dig_product_id: String::new(),
        client_dir: String::new(),
        alternate_shell: String::new(),
        work_dir: String::new(),
        remote_application_mode: false,
        rail_support_level: RailSupportLevel::empty(),
        platform: MajorPlatformType::UNIX,
        hardware_id: None,
        request_data: None,
        autologon: false,
        enable_audio_playback: false,
        enable_audio_capture: false,
        audio_playback_mode: None,
        license_cache: None,
        performance_flags: Default::default(),
        timezone_info: Default::default(),
        compression_type: None,
        enable_server_pointer: true,
        pointer_software_rendering: false,
        multitransport_flags: None,
        support_dyn_vc_gfx_protocol: false,
        rdp_version: gcc::RdpVersion::V5_PLUS,
    }
}
