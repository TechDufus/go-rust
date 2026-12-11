// std::io::IsTerminal on File / Stdout / Stdin / a stderr lock, also called
// as `std::io::IsTerminal::is_terminal(self)` from a user trait of the same
// name implemented for File (is_terminal_polyfill): the path names std's trait.
use std::fs::File;

mod poly {
    pub trait IsTerminal {
        fn is_terminal(&self) -> bool;
    }
    impl IsTerminal for std::fs::File {
        fn is_terminal(&self) -> bool {
            std::io::IsTerminal::is_terminal(self)
        }
    }
    impl IsTerminal for std::io::Stdout {
        fn is_terminal(&self) -> bool {
            std::io::IsTerminal::is_terminal(self)
        }
    }
}

fn main() {
    use poly::IsTerminal;
    let null = File::open("/dev/null").unwrap();
    println!("{}", null.is_terminal());
    let tmp = File::open("/tmp").unwrap();
    println!("{}", tmp.is_terminal());
    let _ = std::io::stdout().is_terminal();
    {
        use std::io::IsTerminal as _;
        let f = File::open("/dev/null").unwrap();
        println!("{}", std::io::IsTerminal::is_terminal(&f));
        let _ = std::io::stdin().is_terminal();
        let _ = std::io::stderr().lock().is_terminal();
    }
    println!("done");
}
