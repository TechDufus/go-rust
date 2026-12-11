use anstyle_query as q;

fn main() {
    for k in ["NO_COLOR", "CLICOLOR", "CLICOLOR_FORCE", "COLORTERM", "TERM", "CI"] {
        std::env::remove_var(k);
    }
    println!("{:?} {} {}", q::clicolor(), q::clicolor_force(), q::no_color());
    println!("{} {} {} {}", q::term_supports_color(), q::term_supports_ansi_color(), q::truecolor(), q::is_ci());

    std::env::set_var("NO_COLOR", "1");
    std::env::set_var("CLICOLOR", "0");
    std::env::set_var("CLICOLOR_FORCE", "1");
    std::env::set_var("COLORTERM", "truecolor");
    std::env::set_var("TERM", "xterm-256color");
    std::env::set_var("CI", "true");
    println!("{:?} {} {}", q::clicolor(), q::clicolor_force(), q::no_color());
    println!("{} {} {} {}", q::term_supports_color(), q::term_supports_ansi_color(), q::truecolor(), q::is_ci());

    std::env::set_var("NO_COLOR", "");
    std::env::set_var("CLICOLOR", "1");
    std::env::set_var("COLORTERM", "24bit");
    std::env::set_var("TERM", "dumb");
    println!("{:?} {}", q::clicolor(), q::no_color());
    println!("{} {}", q::term_supports_color(), q::truecolor());
    std::env::set_var("COLORTERM", "yes");
    println!("{}", q::truecolor());
    std::env::remove_var("TERM");
    println!("{}", q::term_supports_color());
}
