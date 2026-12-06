// unreachable_code after statements that never complete: loops nothing
// breaks out of, calls of `-> !` closures, awaits of `async fn -> !`, also
// when the lint is denied on a statement.
#![deny(unreachable_code)]
#![allow(unused_variables)]
fn a() {
    loop {}
    let a = 3;
}
fn b() {
    loop {
        return;
    }
    let b = 3;
}
fn c() {
    let x = || -> ! { panic!() };
    x();
    let c = 3;
}
fn d() {
    loop {
        'm: loop {
            break 'm;
        }
    }
    let d = 1;
}
fn e() {
    return;
    let e = 1;
}
fn f() {
    loop {
        break;
        let f = 1;
    }
}
// fine
fn g() {
    'o: loop {
        loop {
            break 'o;
        }
    }
    let g = 1;
}
fn h() {
    loop {
        break;
    }
    let h = 1;
}
async fn endless() -> ! {
    loop {}
}
async fn waits() {
    endless().await;
    let w = 1;
}
fn stmt_attr() {
    #[allow(unreachable_code)]
    loop {
        break;
        let x = 1;
    }
}
fn main() {
    #[deny(unreachable_code)]
    loop {
        break;
        "unreachable";
    }
}
