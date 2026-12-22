create_clock -period 40 [get_ports {clk}]
set_clocks_somehow
create_clock -period 10 [get_ports btn]
