// Pinned tests for Wave 9 semantic & recovery checks (plus valid look-alikes).

use ::local_m::sub; // E0432: edition 2021 leading `::` cannot refer to local mod

mod local_m {
    pub mod sub {}
}

// --- Valid look-alikes (must produce NO errors) ---

#[cfg(false)]
fn cfg_disabled_rest_pat() {
    let x @ ..;
}

struct UnitS;
impl UnitS {
    fn ok_self_pat(Self: UnitS) {}
}

trait SliceConst {
    const VALID: u8 = 0;
}
impl SliceConst for [u8] {}

fn valid_lookalikes() {
    let _ = () == ();
    let _: Vec<(u32, i32)> = [1u32].iter().map(|&x| (x, 0)).collect();
    let _ = [|x: i32| x].len();
    match Some(1u8) {
        Some(v) => {
            let _ = v;
        }
        None => {}
    }
    match 0u8 {
        <[u8]>::VALID => {}
        _ => {}
    }
}

// --- Error cases ---

// 1. E0505: move while borrowed via associated-type lifetime projection assigned to unannotated local.
pub trait Proj<'a> {
    type Assoc;
}
impl<'a, T: 'a> Proj<'a> for T {
    type Assoc = &'a T;
}
fn project<'a, T>(t: &'a T) -> <T as Proj<'a>>::Assoc {
    t
}
fn check_assoc_outlives<T: for<'a> Proj<'a>, F: for<'a> FnOnce(<T as Proj<'a>>::Assoc)>(
    x: T,
    f: F,
) {
    let y;
    y = project(&x);
    drop(x); // E0505
    f(y);
}

// 2. E0023: tuple variant pattern arity mismatch on prelude `Some`.
fn check_some_arity() {
    match Some(1u8) {
        Some(a, b) => {
            let _ = (a, b);
        }
        None => {}
    }
}

// 3. E0277: `Vec<NonUnit>` collected from `.map(|...| {})`.
fn check_collect_unit() {
    let _v: Vec<(u32, i32)> = [1u32].iter().map(|_| {}).collect();
}

// 4. E0282: unconstrained closures (discarded stmt in const and `[cl].len()`).
fn check_unconstrained_closure_const() {
    let _: [(); { |x| {}; 0 }] = [];
}

fn check_unconstrained_array_closure() {
    let _ = [|_: _| ()].len();
}

// 5. E0308: unit vs integer comparison and scalar vs nested range end.
fn check_mismatches() {
    let _ = () == 42;
    let _ = 0..=(..1);
}

// 6. E0422: unresolved struct in struct pattern.
fn check_struct_pat_e0422() {
    let MissingStruct { a } = todo!();
    let _ = a;
}

// 7. E0423: std crate module used as value.
fn check_std_value_e0423() {
    std;
}

// 8. E0533: `Self` unit pattern in inherent impl of a non-unit struct.
struct Braced {}
impl Braced {
    fn bad_self_pat(Self: Braced) {}
}

// 9. E0574: struct literal naming a macro in scope.
macro_rules! my_mac {
    () => {};
}
fn check_macro_struct_e0574() {
    let _ = my_mac {};
}

// 10. E0599: QSelf slice associated item not found in pattern.
fn check_qself_pat_e0599() {
    match 0u8 {
        <[u8]>::Missing => {}
        _ => {}
    }
}

// 11. E0539: malformed `#[cfg]` on expression statement.
fn check_expr_cfg_e0539() {
    #[cfg]
    ();
}

fn main() {}
