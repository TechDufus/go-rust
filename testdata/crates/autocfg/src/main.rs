fn main() {
    println!("has_std_hashmap={}", cfg!(has_std_hashmap));
    println!("has_nonexistent={}", cfg!(has_nonexistent));
    println!("rustc_1_0={}", cfg!(rustc_1_0));
    println!("rustc_99_0={}", cfg!(rustc_99_0));
    println!("has_debug_trait={}", cfg!(has_debug_trait));
    println!("has_u128_ty={}", cfg!(has_u128_ty));
    println!("has_expr={}", cfg!(has_expr));
    println!("has_const={}", cfg!(has_const));
    println!("has_std={}", cfg!(has_std));
}
