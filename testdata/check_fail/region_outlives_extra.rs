// Region / outlives / variance extensions:
// - raw pointer coercions, fat `dyn` pointer casts, invariant pointer comparisons
// - trait object generic/assoc arg invariance and `dyn Fn(...)` variance
// - type alias expansion, associated type receiver elision, `Self` struct ctor
// - `let` / `match` local & `ref mut` invariance, WF annotations, unsizing,
//   turbofish / method / trait / assoc-const outlives, plus valid look-alikes.
#![allow(dead_code, unused_variables, unused_mut)]

use std::cell::Cell;
use std::fmt::Debug;

// 1. Raw pointer coercions & fat `dyn` pointer casts.
trait Tr {}
fn ptr_coercion_err<'a, 'b>(x: &'a &'a i32) -> *const &'b i32 {
    x
}
fn ptr_mut_to_const_err<'a, 'b>(x: *mut &'a i32) -> *const &'b i32 {
    x
}
fn fat_dyn_cast_err<'a>(p: *mut (dyn Tr + 'a)) -> *mut (dyn Tr + 'static) {
    p as _
}

// 2. Trait object argument invariance & `dyn FnOnce` variance.
trait Get<T>: 'static {
    fn get(&self) -> T;
}
fn dyn_arg_inv<'min, 'max>(v: Box<dyn Get<&'max i32>>) -> Box<dyn Get<&'min i32>>
where
    'max: 'min,
{
    v
}
struct InvDyn<'a>(Box<dyn FnOnce(&mut &'a i32) + 'static>);
fn inv_dyn_ret<'r>(x: InvDyn<'r>) -> InvDyn<'static> {
    x
}

// 3. Type aliases & `Self` struct constructor lifetime mismatch.
type AliasRef<'a> = &'a i32;
type BoxAlias<'a> = Box<AliasRef<'a>>;
struct Holder<'a> {
    f: BoxAlias<'a>,
}
impl Holder<'_> {
    fn bad_self_ctor<'a>(f: BoxAlias<'a>) -> Holder<'a> {
        Self { f }
    }
}

// 4. `let` / `match` `ref mut` invariance & local tracking.
struct Wrap<'b>(&'b i32);
impl<'b> Wrap<'b> {
    fn match_ref_mut<'a>(&'a mut self) -> &'a mut &'a i32 {
        match self.0 {
            ref mut x => x,
        }
    }
    fn let_ref_mut<'a>(&'a mut self) -> &'a mut &'a i32 {
        let ref mut x = self.0;
        x
    }
}

fn lub_if_local<'a>(cond: bool, x: &'a str) -> &'static str {
    if cond {
        "ok"
    } else {
        let s: &'a str = x;
        s
    }
}

// 5. `let` annotation with `ref mut` invariance on fn pointers.
struct FnWrap<T>(T);
fn let_ref_mut_fnptr<'a>(mut x: FnWrap<fn(&'a str)>) {
    let FnWrap(ref mut _y): FnWrap<fn(&'static str)> = x;
}

// 6. Unsizing coercion (`&'a T -> &'static dyn Debug`, `Box::new(v)`).
fn unsize_ref<'a>(x: &'a u32) -> &'static dyn Debug {
    x
}
fn unsize_box<'a, 'b>(v: &'a [u8]) -> Box<dyn Debug + 'b> {
    Box::new(v)
}

// 7. Method receiver & trait method & associated constant outlives.
trait Bar<'a> {
    const C: &'a u32;
    fn need_a(&'a self);
    fn call_from_elided(&self) {
        self.need_a();
    }
}
fn assoc_const_err<'a, T: Bar<'a>>() -> &'static u32 {
    T::C
}

trait GetRef<'a> {
    fn get_ref(&self) -> &'a i32;
}
fn early_bound_method<'a, 'b, G: GetRef<'a>>(g: G) -> &'b i32 {
    g.get_ref()
}

// 8. Standalone struct where-clause & turbofish `'static` bound.
struct BoundStruct<'a: 'b, 'b> {
    x: Cell<&'a u32>,
    y: Cell<&'b u32>,
}
fn struct_where_err<'a, 'b>(x: Cell<&'a u32>, y: Cell<&'b u32>) {
    BoundStruct { x, y };
}
fn need_static<T: 'static>() {}
fn turbofish_static_err<'a>() {
    need_static::<&'a u32>();
}

// 9. Valid look-alikes that MUST stay accepted.
fn ok_ptr_coercion<'a: 'b, 'b>(x: &'a &'a i32) -> *const &'b i32 {
    x
}
fn ok_ptr_mut_to_const<'a: 'b, 'b>(x: *mut &'a i32) -> *const &'b i32 {
    x
}
fn ok_cmp_const_ptr<'a, 'b>(x: *const &'a i32, y: *const &'b i32) -> bool {
    x == y
}
fn ok_cmp_hr_fnptr<'a>(f: fn(&'a i32), g: fn(&i32)) -> bool {
    f == g
}
fn ok_dyn_hr_fn<'c, 'b>(f: &'c &'b dyn Fn(&i32)) -> &'c &'b dyn Fn(&'static i32) {
    f
}
fn ok_let_move_fnptr<'a>(x: FnWrap<fn(&'a str)>) {
    let FnWrap(_y): FnWrap<fn(&'static str)> = x;
}
fn ok_unsize_box<'a: 'b, 'b>(v: &'a [u8]) -> Box<dyn Debug + 'b> {
    Box::new(v)
}
fn ok_box_closure<'a>(x: &'a i32) -> Box<dyn FnMut() -> i32 + 'a> {
    Box::new(move || *x)
}
fn ok_self_ctor<'a>(f: BoxAlias<'a>) -> Holder<'a> {
    Holder { f }
}
fn ok_struct_where<'a: 'b, 'b>(x: Cell<&'a u32>, y: Cell<&'b u32>) {
    BoundStruct { x, y };
}
fn ok_turbofish_static() {
    need_static::<&'static u32>();
}
fn ok_assoc_const<'a, T: Bar<'a>>() -> &'a u32 {
    T::C
}
struct Cov<'a>(&'a u32);
impl<'a> Cov<'a> {
    fn take_self(&'a self) {}
    fn call_shared(&self) {
        self.take_self();
    }
    fn call_mut(&mut self) {
        self.take_self();
    }
    fn take_arg(&self, _x: &'a u32) {}
}
fn ok_cov_arg<'a, 'b>(c: &Cov<'a>, x: &'b u32) {
    c.take_arg(x);
}
struct Handle<'a, 'b>
where
    'b: 'a,
{
    src: &'a mut Cov<'b>,
}
impl<'a, 'b> Handle<'a, 'b>
where
    'b: 'a,
{
    fn new(src: &'a mut Cov<'b>) -> Handle<'a, 'b> {
        Handle { src }
    }
}
impl<'a> Cov<'a> {
    fn make_handle<'b>(&'b mut self) -> Option<Handle<'b, 'a>> {
        Some(Handle::new(self))
    }
}

fn main() {}
