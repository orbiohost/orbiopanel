package commands

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func filtered(t *testing.T, in string) string {
	t.Helper()
	b, err := io.ReadAll(newDefinerFilter(strings.NewReader(in)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDefinerFilter(t *testing.T) {
	cases := map[string]string{
		// mariadb-dump: triggers, views, routines, events.
		"/*!50003 CREATE*/ /*!50017 DEFINER=`root`@`localhost`*/ /*!50003 TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1 */;;\n": "/*!50003 CREATE*/ /*!50017 */ /*!50003 TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1 */;;\n",
		"/*!50013 DEFINER=`shop_app`@`%` SQL SECURITY DEFINER */\n":                                                                        "/*!50013  SQL SECURITY DEFINER */\n",
		"CREATE DEFINER=`root`@`localhost` PROCEDURE `p`()\n":                                                                              "CREATE  PROCEDURE `p`()\n",
		"/*!50106 CREATE*/ /*!50117 DEFINER=root@localhost*/ /*!50106 EVENT `e` ON SCHEDULE EVERY 1 DAY DO SELECT 1 */ ;;\n":               "/*!50106 CREATE*/ /*!50117 */ /*!50106 EVENT `e` ON SCHEDULE EVERY 1 DAY DO SELECT 1 */ ;;\n",
		"create definer = 'x'@'y' function f() returns int return 1;\n":                                                                    "create  function f() returns int return 1;\n",
		"CREATE DEFINER=CURRENT_USER() VIEW v AS SELECT 1;\n":                                                                              "CREATE  VIEW v AS SELECT 1;\n",
		// Data is never touched.
		"INSERT INTO `t` VALUES ('DEFINER=`root`@`localhost`');\n": "INSERT INTO `t` VALUES ('DEFINER=`root`@`localhost`');\n",
		"  insert into t values ('definer=root@localhost');\n":     "  insert into t values ('definer=root@localhost');\n",
		"SELECT 'no clause here';\n":                               "SELECT 'no clause here';\n",
		// mariadb-dump 10.11+: rows on their own lines under INSERT ... VALUES.
		"(2,'DEFINER=`root`@`localhost`'),\n":         "(2,'DEFINER=`root`@`localhost`'),\n",
		"SELECT 'x' AS DEFINER=`a`@`b`;\n":            "SELECT 'x' AS DEFINER=`a`@`b`;\n",
		"CREATE DEFINER=`a`@`b` VIEW v AS SELECT 1":   "CREATE  VIEW v AS SELECT 1",
		"ALTER DEFINER=`a`@`b` VIEW v AS SELECT 1;\n": "ALTER  VIEW v AS SELECT 1;\n",
		"": "",
	}
	for in, want := range cases {
		if got := filtered(t, in); got != want {
			t.Errorf("filter(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	// Lines longer than the filter's window pass through byte for byte.
	long := "CREATE DEFINER=`root`@`h` /* " + strings.Repeat("x", definerLineMax*2) + " */;\nCREATE DEFINER=`a`@`b` VIEW v;\n"
	got := filtered(t, long)
	if !strings.HasPrefix(got, "CREATE DEFINER=`root`@`h` /* xxx") || !strings.HasSuffix(got, " */;\nCREATE  VIEW v;\n") {
		t.Errorf("long line: prefix %q suffix %q", got[:40], got[len(got)-30:])
	}
}

func TestDumpPath(t *testing.T) {
	for p, gz := range map[string]bool{"a.sql": false, "backups/db/x.sql.gz": true, "x.sql.gz/": true} {
		got, isGz, err := dumpPath(p)
		if err != nil || isGz != gz || got == "" {
			t.Errorf("%q: %q %v %v", p, got, isGz, err)
		}
	}
	for _, p := range []string{"", ".", ".sql", "/x.sql", "x.txt", "x.gz", "dir/.sql.gz", "../x.sql", "x.sql\x00"} {
		if _, _, err := dumpPath(p); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestLockDBOnePerAccount(t *testing.T) {
	unlock, err := lockDB("lockshop_")
	must(t, err)
	if _, err := lockDB("lockshop_"); !errors.Is(err, errDbBusy) {
		t.Fatalf("second lock: %v", err)
	}
	other, err := lockDB("lockother_")
	must(t, err)
	other()
	unlock()
	again, err := lockDB("lockshop_")
	must(t, err)
	again()
}

func TestImportUserNameIsNotACustomerName(t *testing.T) {
	if dbNameRe.MatchString(importUserName) {
		t.Fatal("customers could create the import user")
	}
	if !fullNameRe.MatchString("shop" + "_" + importUserName) {
		t.Fatal("the import user is not a valid full name")
	}
}

func TestFirstLine(t *testing.T) {
	in := "-------------- CREATE DATABASE x --------------  ERROR 1044 (42000) at line 1: Access denied"
	if got := firstLine(in); got != "ERROR 1044 (42000) at line 1: Access denied" {
		t.Fatalf("got %q", got)
	}
	if got := firstLine("  something else  "); got != "something else" {
		t.Fatalf("got %q", got)
	}
}
