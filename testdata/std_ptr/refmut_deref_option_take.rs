// `match cell.borrow_mut().take() { Some(core) => core, .. }` is Option::take
// through RefMut's Deref, so `core` is the Box (tokio's multi_thread
// worker run_task), even when `&mut core` is later passed as `&mut Core`.
use std::cell::RefCell;
use std::ops::ControlFlow;

struct Core {
    n: u32,
    lifo: Option<u32>,
}

impl Core {
    fn end(&mut self) {
        self.n += 100;
    }
}

struct Ctx {
    core: RefCell<Option<Box<Core>>>,
}

fn budget<R>(f: impl FnOnce() -> R) -> R {
    f()
}

impl Ctx {
    fn reset(&self, core: &mut Core) {
        core.n += 1;
    }

    fn run_task(&self, mut core: Box<Core>) -> ControlFlow<(), Box<Core>> {
        core.n += 1;
        *self.core.borrow_mut() = Some(core);
        budget(|| loop {
            let mut core = match self.core.borrow_mut().take() {
                Some(core) => core,
                None => return ControlFlow::Break(()),
            };
            let task = match core.lifo.take() {
                Some(t) => t,
                None => {
                    self.reset(&mut core);
                    core.end();
                    return ControlFlow::Continue(core);
                }
            };
            core.n += task;
            *self.core.borrow_mut() = Some(core);
        })
    }
}

fn main() {
    let c = Ctx { core: RefCell::new(None) };
    match c.run_task(Box::new(Core { n: 1, lifo: Some(5) })) {
        ControlFlow::Continue(core) => println!("continue {}", core.n),
        ControlFlow::Break(()) => println!("break"),
    }
}
