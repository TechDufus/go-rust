fn main() {
    let ac = autocfg::new();
    ac.emit_path_cfg("std::collections::HashMap", "has_std_hashmap");
    ac.emit_path_cfg("std::no::such::path", "has_nonexistent");
    ac.emit_rustc_version(1, 0);
    ac.emit_rustc_version(99, 0);
    ac.emit_trait_cfg("std::fmt::Debug", "has_debug_trait");
    ac.emit_type_cfg("u128", "has_u128_ty");
    ac.emit_expression_cfg("1u32 + 2", "has_expr");
    ac.emit_constant_cfg("u8::MAX as u32 + 1", "has_const");
    ac.emit_sysroot_crate("std");
    autocfg::rerun_path("build.rs");
    for cfg in [
        "has_std_hashmap",
        "has_nonexistent",
        "rustc_1_0",
        "rustc_99_0",
        "has_debug_trait",
        "has_u128_ty",
        "has_expr",
        "has_const",
    ] {
        autocfg::emit_possibility(cfg);
    }
    println!("cargo:rustc-check-cfg=cfg(has_sysroot_crate_std)");
    println!("cargo:rustc-check-cfg=cfg(has_path_std_collections_HashMap)");
    println!("cargo:rustc-check-cfg=cfg(has_std)");
}
