// main returning Result<ExitCode, E>: the process exits with the ExitCode's
// status (3); ExitCode's Debug is std's Unix form.
use std::process::ExitCode;
#[derive(Debug)]
struct E(u8);
fn main() -> Result<ExitCode, E> {
    println!("{:?} {:?}", ExitCode::SUCCESS, ExitCode::from(7));
    if std::env::args().count() > 5 {
        return Err(E(1));
    }
    Ok(ExitCode::from(3))
}
