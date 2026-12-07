// E0597 and E0716: field/deref/loop escapes, dropck cycles, const/static
// borrows and unpromotable temporaries, inherent UFCS & associated-type
// normalization, conditional Copy<'static>, impl Trait & HRTB closure returns,
// and temporary lifetime rules (with valid look-alikes).
#![allow(dead_code, unused_variables, unused_must_use, static_mut_refs)]

use std::cell::{Cell, RefCell};
use std::sync::Mutex;

// --- 1. Field & deref assignment escapes, dropck ---

struct DropHolder<'a> {
    r: Option<&'a u32>,
}
impl<'a> Drop for DropHolder<'a> {
    fn drop(&mut self) {}
}

fn field_dropck() {
    let mut h = DropHolder { r: None };
    let y = 0u32;
    h.r = Some(&y); // E0597
}

fn tuple_let_dropck() {
    let (mut h, y) = (DropHolder { r: None }, 0u32);
    h.r = Some(&y); // E0597
}

fn deref_static_assign(x: &mut Option<&'static mut isize>) {
    let mut z = (0, 0);
    *x = Some(&mut z.1); // E0597
}

struct SelfCycle<'a>(Cell<Option<&'a SelfCycle<'a>>>);
impl<'a> Drop for SelfCycle<'a> {
    fn drop(&mut self) {}
}

fn cell_self_cycle() {
    let v = SelfCycle(Cell::new(None));
    v.0.set(Some(&v)); // E0597
}

// --- 2. Loop back-edge escapes ---

fn loop_var_escape() {
    let x = 3;
    let mut p = &x;
    loop {
        let y = 1 + *p;
        p = &y; // E0597
    }
}

fn loop_vec_escape() {
    let mut v = vec![];
    for _ in 0..3 {
        let z = 1;
        v.push(&z); // E0597
    }
}

fn borrow_id<T>(x: &T) -> &T { x }

fn loop_box_deref_escape(mut make_box: impl FnMut() -> Box<isize>) {
    let mut y: &isize;
    loop {
        let x = make_box();
        y = borrow_id(&*x); // E0597
        if *x == 0 { break; }
    }
    let _ = *y;
}

// --- 3. Const/static initializers, static mut & const fn items ---

const BAD_CONST: &'static isize = {
    let p = 3;
    &p // E0597
};

static FOO_STATIC: u8 = 42;
static mut BAR_STATIC: &u8 = &FOO_STATIC;

fn assign_static_mut() {
    let n = 42u8;
    unsafe {
        BAR_STATIC = &n; // E0597
    }
}

const STATIC_FN: fn(&'static ()) = |_| {};

fn call_const_fn() {
    let x = ();
    STATIC_FN(&x); // E0597
}

// --- 4. Unpromotable expressions in &'static (E0716) ---

#[repr(C)]
union RawU {
    a: &'static u32,
    b: usize,
}

const CELL_OPT_ASSIGNED: Option<Cell<i32>> = {
    let mut x = None;
    if false {
        x = Some(Cell::new(4));
    }
    x
};

static S_VAL: u32 = 50;

fn unpromotable_statics() {
    let _: &'static bool = &(42 as *const i32 == 43 as *const i32); // E0716
    let _: &'static usize = &(&1 as *const i32 as usize + 1); // E0716
    let _: &'static bool = &unsafe { RawU { a: &1 }.b == RawU { a: &2 }.b }; // E0716
    let _: &'static _ = &CELL_OPT_ASSIGNED; // E0716
    let _: &'static [&'static u32] = &[&S_VAL]; // E0716
}

// --- 5. Inherent UFCS, associated-type normalization, Box<dyn Trait> default ---

struct Wrap<'a> {
    x: &'a u32,
}
impl<'a> Wrap<'a> {
    fn new<T>(x: &'a u32, _y: T) -> Self {
        Self { x }
    }
}

fn inherent_ufcs<'a>() {
    let v = 22u32;
    let _ = Wrap::<'a>::new(&v, 0); // E0597
    let _ = <Wrap<'a>>::new::<&'a u32>(&v, &v); // E0597 (x2)
}

trait NormOut {
    type Out;
}
impl NormOut for () {
    type Out = &'static u32;
}

fn normalized_static() {
    let a = 22u32;
    let _: <() as NormOut>::Out = &a; // E0597
}

trait Marker {}
impl<T> Marker for T {}
fn req_box(_: Box<dyn Marker>) {}

fn box_dyn_static() {
    let local = 0;
    let r = &local; // E0597
    req_box(Box::new(r));
}

// --- 6. Temporaries (E0716) ---

fn id_t<T>(x: T) -> T { x }
fn temp_str() -> String { String::from("hi") }
fn gimme_tuple(x: &(u32,)) -> &u32 { &x.0 }

fn temp_errors() {
    let p = std::convert::identity(&temp_str()); // E0716
    let _q = p;

    let some = Some;
    let g = some(&temp_str()); // E0716
    let _ = g;

    let v = vec![&id_t(3)]; // E0716
    let _ = v;

    let x = gimme_tuple({
        let v = 22;
        &(v,) // E0716
    });
    let _ = x;

    let mut r = 0;
    let rc = RefCell::new((&mut r, 0));
    let val: &_ = rc.borrow().0; // E0716
    let _ = val;

    let msg;
    match Some(temp_str()) { // E0716
        Some(ref m) => msg = m,
        None => return,
    }
    let _ = msg;
}

// --- 7. Returning locals from -> impl Trait, HRTB closures, Copy<'static> ---

trait Tr {}
struct Hold<'a>(&'a ());
impl<'a> Tr for Hold<'a> {}

fn ret_impl_trait() -> impl Tr {
    let x = ();
    Hold(&x) // E0597
}

fn take_hrtb(_: impl FnOnce(&u32) -> &u32) {}

fn hrtb_closure_ret() {
    let x = 22;
    take_hrtb(|_| &x); // E0597
}

#[derive(Clone)]
struct StaticCopy<'a>(&'a u32);
impl Copy for StaticCopy<'static> {}

fn static_copy_use() {
    let s = 2;
    let a = StaticCopy(&s); // E0597
    drop(a);
    drop(a);
}

fn block_mutex_escape() {
    let lock = {
        let x = 1;
        Mutex::new(&x) // E0597
    };
    let _ = lock;
}

// --- Valid look-alikes (must NOT trigger errors) ---

const CELL_OPT_NONE: Option<Cell<i32>> = None;
const CELL_OPT_BLOCK_NONE: Option<Cell<i32>> = {
    let x = None;
    x
};
const GOOD_CONST: &'static isize = {
    let p: &'static isize = &3;
    p
};

fn take_elided_box(_: Box<dyn Marker + '_>) {}
fn take_non_hrtb<'a>(_: impl FnOnce(&'a u32) -> &'a u32) {}

fn valid_lookalikes() {
    // Promoted consts without active Cell
    let _: &'static _ = &CELL_OPT_NONE;
    let _: &'static _ = &CELL_OPT_BLOCK_NONE;
    let _: &'static u32 = &S_VAL;
    let _: &'static mut [u32] = &mut [];
    let _: &'static *const i32 = &(42 as *const i32);

    // Loop overwrite never read, and loop with unconditional break
    let x = 3;
    let mut p = &x;
    loop {
        let y = 1;
        p = &y;
        break;
    }
    let mut v = vec![];
    loop {
        let z = 1;
        v.push(&z);
        break;
    }

    // Box<dyn Trait + '_> allows local borrows; cast in expr position is inferred
    let local = 0;
    let r = &local;
    take_elided_box(Box::new(r) as Box<dyn Marker>);

    // Non-HRTB closure may return borrow of local; HRTB may return param or promoted lit
    take_non_hrtb(|_| &local);
    take_hrtb(|a| a);
    take_hrtb(|_| &22);

    // Let-extended block tail, array literal, RefCell with Copy field
    let ext = { let v = 1; &(v,) };
    let _ = ext;
    let arr = [&id_t(3)];
    let _ = arr;
    let imm = 0;
    let rc_copy = RefCell::new((&imm, 1));
    let val: &_ = rc_copy.borrow().0;
    let _ = val;

    // Guarded match arm drop order is more permissive than unguarded
    match (DropHolder { r: None }, 1u32) {
        (mut h, ref y) if true => h.r = Some(y),
        _ => {}
    }

    // DropHolder declared AFTER y (valid drop order)
    let y2 = 0u32;
    let mut h2 = DropHolder { r: None };
    h2.r = Some(&y2);

    // Raw pointer cast out of inner block is valid
    let _ = {
        let q = 0;
        { &q as *const i32 }
    };
}

fn main() {}
