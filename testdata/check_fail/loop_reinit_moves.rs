// E0382 in loops: a value moved in an iteration and assigned again in every
// branch of an if/else or match that reaches the loop's end is not used
// moved by the next iteration; one branch that leaves it moved is an error.
#![allow(unused)]
fn take(_: String) {}
fn b(mut t: String, c: bool) { loop { take(t); if c { t = String::new(); } } }
fn d(mut t: String, c: bool) { loop { take(t); match c { true => t = String::new(), false => {} } } }
// fine
fn a(mut t: String, c: bool) { loop { take(t); if c { t = String::new(); } else { return; } } }
fn e(mut t: String, c: bool) { loop { take(t); if c && { t = String::new(); true } { } else { return; } } }
struct T(String);
struct S { t: String }
impl S {
    fn run(self) {
        let Self { mut t } = self;
        loop {
            let task = Self { t };
            match wait(task) {
                Ok(()) => return,
                Err(task) => {
                    t = task.t;
                }
            }
        }
    }
}
fn wait(s: S) -> Result<(), S> { Err(s) }
fn f(mut t: String) {
    loop {
        let task = S { t };
        match wait(task) {
            Ok(()) => return,
            Err(task) => {
                t = task.t;
            }
        }
    }
}
fn main() {}
