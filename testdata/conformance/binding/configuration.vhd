-- The component configurations of a configuration declaration, over two
-- levels: the port map of the binding associates a port that is itself
-- associated in parts, with another index range and direction than the
-- entity's. The generic of the component gives the entity's width.
--
-- std: 2008
-- top: whole

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity leaf is
  generic (w : positive := 1; tag : string := "leaf");
  port (
    clk : in std_logic;
    d : in std_logic_vector(w - 1 downto 0);
    q : out std_logic_vector(w - 1 downto 0);
    n : out natural
  );
end entity leaf;

architecture rtl of leaf is
begin
  process (clk) is
    variable count : natural := 0;
  begin
    if rising_edge(clk) then
      q <= d;
      n <= to_integer(unsigned(d));
      count := count + 1;
      report tag & integer'image(count) & " d = " & to_string(d);
    end if;
  end process;
end architecture rtl;

library ieee;
use ieee.std_logic_1164.all;

entity mid is
  port (
    ck : in std_logic;
    x : in std_logic_vector(0 to 7);
    y : out std_logic_vector(0 to 7);
    c : out natural
  );
end entity mid;

architecture rtl of mid is
  component cell is
    generic (size : positive := 2);
    port (
      k : in std_logic;
      i : in std_logic_vector(0 to size - 1);
      o : out std_logic_vector(0 to size - 1);
      m : out natural
    );
  end component cell;

  signal c1, c2 : natural;
begin
  lo : cell generic map (4) port map (ck, x(0 to 3), y(0 to 3), c1);
  hi : cell generic map (4) port map (k => ck, i(0 to 1) => x(4 to 5),
    i(2 to 3) => x(6 to 7), o(0) => y(4), o(1) => y(5),
    o(2 to 3) => y(6 to 7), m => c2);
  c <= c1 * 100 + c2;
end architecture rtl;

library ieee;
use ieee.std_logic_1164.all;

entity configuration_tb is
end entity configuration_tb;

architecture sim of configuration_tb is
  component box is
    port (
      a : in std_logic_vector(7 downto 0);
      b : out std_logic_vector(7 downto 0);
      t : in std_logic;
      s : out natural
    );
  end component box;

  signal clk : std_logic := '0';
  signal a, b : std_logic_vector(7 downto 0) := x"A5";
  signal s : natural;
begin
  g : for i in 1 to 1 generate
    u : box port map (a, b, clk, s);
  end generate g;

  stim : process is
  begin
    for i in 0 to 2 loop
      clk <= '1' after 1 ns, '0' after 2 ns;
      a <= not a(6 downto 0) & a(7) after 2 ns;
      wait for 2 ns;
      report to_string(b) & " " & integer'image(s);
    end loop;
    wait;
  end process stim;
end architecture sim;

configuration mid_cfg of mid is
  for rtl
    for all : cell use entity work.leaf(rtl)
      generic map (w => size, tag => "cell")
      port map (clk => k, d => i, q => o, n => m);
    end for;
  end for;
end configuration mid_cfg;

configuration whole of configuration_tb is
  for sim
    for g
      for u : box use configuration work.mid_cfg
        port map (ck => t, x => a, y => b, c => s);
      end for;
    end for;
  end for;
end configuration whole;
