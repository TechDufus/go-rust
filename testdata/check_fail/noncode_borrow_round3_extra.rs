// Pinned compile-fail tests for Wave 7 Round 3 rules (E0307, E0381, E0382,
// E0424, E0446, E0496, E0509, E0521, E0572, E0594, E0597, E0728, E0733, and
// noncode diagnostics) alongside valid look-alikes.

use std::cell::Cell;
use std::pin::Pin;

// --- E0307: invalid `self` parameter type ---
struct OtherTy;
trait BadSelfTrait<T> {
    fn bad_param(self: T);
    fn bad_cell(self: Cell<&Self>);
    fn bad_concrete(self: &OtherTy);
    // Valid look-alikes:
    fn ok_ref(self: &Self);
    fn ok_pin_box(self: Pin<Box<Self>>);
}
struct GoodSelf;
type GoodAlias = GoodSelf;
impl GoodAlias {
    fn ok_alias(self: &GoodAlias) {}
    fn ok_double_ref(self: &&GoodSelf) {}
}

// --- E0424: `self` outside method with `self` ---
struct SelfScope;
impl SelfScope {
    fn ok_method(&self) {
        let _ = self;
    }
    fn no_self_param() {
        let _ = self;
    }
}

// Valid look-alike: private trait with private assoc type (no E0446)
struct PrivType;
trait LocalPrivTrait {
    type C;
}
impl LocalPrivTrait for u8 {
    type C = PrivType;
}

// --- E0496: shadowed lifetime ---
struct LtHolder<'a>(&'a i32);
impl<'a> LtHolder<'a> {
    fn shadow_fn<'a>(&self, _x: &'a i32) {}
    fn ok_distinct<'b>(&self, _x: &'b i32) {}
    fn ok_nested_item(&self) {
        fn inner<'a>(_x: &'a i32) {}
        let _ = inner;
    }
}

// --- E0572: return outside function body ---
const BAD_RET: u32 = return 0;
const OK_CLOSURE_RET: fn() -> u32 = || return 0;

// --- E0728: `await` outside async fn/block ---
async fn dummy_async() -> i32 {
    1
}
fn bad_await() {
    let _ = dummy_async().await;
}
async fn ok_await() -> i32 {
    dummy_async().await
}

// --- E0733: unboxed recursion in async fn ---
async fn bad_rec_async(n: usize) -> usize {
    if n > 0 {
        bad_rec_async(n - 1).await
    } else {
        0
    }
}
async fn ok_boxed_async(n: usize) -> usize {
    if n > 0 {
        Box::pin(ok_boxed_async(n - 1)).await
    } else {
        0
    }
}

// --- E0381: possibly-uninitialized after `while` ---
fn bad_while_uninit(cond: bool) -> i32 {
    let x: i32;
    while cond {
        x = 1;
        break;
    }
    x
}
fn ok_loop_init() -> i32 {
    let x: i32;
    loop {
        x = 1;
        break;
    }
    x
}

// --- E0509: cannot move out of Drop struct ---
struct HasDrop {
    s: String,
    n: i32,
}
impl Drop for HasDrop {
    fn drop(&mut self) {}
}
fn bad_drop_match(d: HasDrop) {
    match d {
        HasDrop { s: moved, .. } => {
            let _ = moved;
        }
    }
}
fn ok_drop_copy_field(d: HasDrop) -> i32 {
    let HasDrop { n, .. } = d;
    n
}

// --- E0594: mutating captured var in `Fn` closure ---
fn call_fn<F: Fn()>(_f: F) {}
fn call_fn_mut<F: FnMut()>(_f: F) {}
fn test_fn_capture() {
    let mut c = 0;
    call_fn(|| c += 1);
    call_fn_mut(|| c += 1);
}

// --- E0382: non-Copy associated type used twice ---
trait AssocTr {
    type Item;
}
trait CopyAssocTr
where
    Self::Item: Copy,
{
    type Item;
}
fn bad_assoc_move<T: AssocTr>(x: T::Item) -> (T::Item, T::Item) {
    (x, x)
}
fn ok_assoc_copy<T: CopyAssocTr>(x: T::Item) -> (T::Item, T::Item) {
    (x, x)
}

// --- E0597: dropck cycle ---
struct DropNode<'a>(Cell<Option<&'a DropNode<'a>>>);
impl Drop for DropNode<'_> {
    fn drop(&mut self) {}
}
struct NoDropNode<'a>(Cell<Option<&'a NoDropNode<'a>>>);
fn test_dropck_cycles() {
    let a = DropNode(Cell::new(None));
    let b = DropNode(Cell::new(None));
    a.0.set(Some(&b));
    b.0.set(Some(&a));

    // Valid look-alike without Drop:
    let c = NoDropNode(Cell::new(None));
    let d = NoDropNode(Cell::new(None));
    c.0.set(Some(&d));
    d.0.set(Some(&c));
}

// --- E0521: GAT `for<'a>` forcing `'static` ---
trait Lending {
    type Item<'a>
    where
        Self: 'a;
}
impl Lending for &str {
    type Item<'a> = () where Self: 'a;
}
fn need_lending<I>(_: I)
where
    I: Lending,
    for<'a> I::Item<'a>: Sized,
{
}
fn bad_e0521(s: &str) {
    need_lending(s);
}
fn ok_e0521(s: &'static str) {
    need_lending(s);
}

// --- Noncode: fn-ptr contravariance & assoc type invariance ---
fn bad_fn_ptr_contra<'a>(f: impl FnOnce(fn(&'a i32)), x: fn(&'static i32)) {
    f(x);
}
fn ok_fn_ptr_same<'a>(f: impl FnOnce(fn(&'a i32)), x: fn(&'a i32)) {
    f(x);
}

fn main() {
    let _ = OK_CLOSURE_RET;
    let _ = ok_await;
    let _ = ok_boxed_async;
    let _ = ok_loop_init;
    let _ = ok_drop_copy_field;
    let _ = test_fn_capture;
    let _ = test_dropck_cycles;
    let _ = ok_e0521;
}
