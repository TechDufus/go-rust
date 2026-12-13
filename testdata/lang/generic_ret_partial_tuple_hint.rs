// `let (core, ret) = set_scheduler(ctx, || f(core, ctx))`: the let's tuple
// hint knows only `ret`, so R comes from the closure's return (tokio's
// CoreGuard::enter), not from a half-known want.
use std::cell::RefCell;

struct Core {
    n: u32,
}

struct Ctx {
    core: RefCell<Option<Box<Core>>>,
}

fn set_scheduler<R>(ctx: &Ctx, f: impl FnOnce() -> R) -> R {
    let _ = ctx;
    f()
}

fn enter<F, R>(ctx: &Ctx, f: F) -> R
where
    F: FnOnce(Box<Core>, &Ctx) -> (Box<Core>, R),
{
    let core = ctx.core.borrow_mut().take().expect("core missing");
    let (core, ret) = set_scheduler(ctx, || f(core, ctx));
    *ctx.core.borrow_mut() = Some(core);
    ret
}

fn main() {
    let ctx = Ctx { core: RefCell::new(Some(Box::new(Core { n: 4 }))) };
    let r: Option<()> = enter(&ctx, |mut core, _c| {
        core.n += 1;
        (core, Some(()))
    });
    let s = enter(&ctx, |core, _c| {
        let v = core.n * 10;
        (core, v)
    });
    println!("{:?} {} {}", r, s, ctx.core.borrow().as_ref().map(|c| c.n).unwrap_or(0));
}
