import React, { createContext, useState, useEffect } from 'react';
import useMediaQuery from '@mui/material/useMediaQuery';

export const Context = createContext();

export const LegacyStatusList = [
  "Contacted",
  "Lead",
  "Demo Done",
  "Customer",
  "Old Customer",
  "Old Lead",
  "Open Source",
  "Internal",
  "Sub Org",
  "Student",
  "Creator",
  "Testing Shuffle",
  "Distribution Partner",
]

export const OrgStatusMapping = {
  POC: 'POC License',
  OldCustomer: 'Enterprise License (Legacy)',
  CloudTrial: 'Scale License Cloud Trial',
  Customer: 'Scale License Cloud',
  OnpremCustomer: 'Scale License Onprem',
  OpenSourceLicense: 'Open Source License',
  BusinessLicenseCloud: 'Business License Cloud',
  BusinessLicenseOnprem: 'Business License Onprem',
  EnterpriseLicenseCloud: 'Enterprise License Cloud',
  EnterpriseLicenseOnprem: 'Enterprise License Onprem',
  IntegrationPartner: 'Integration Partner',
  ServicePartner: 'Service Partner',
  ChannelPartner: 'Channel Partner',
  TechnologyPartner: 'Technology Partner',
}

export const isCloud = (() => {
  if (typeof window === "undefined" || window.location === undefined) {
    return true
  }

  const { host, hostname } = window.location
  if (host === "localhost:3002") {
    return true
  }

  if (/^shuffler-pr-previews(-au)?--/.test(hostname) && hostname.endsWith(".web.app")) {
    return true
  }

  return hostname === "shuffler.io" || hostname.endsWith(".shuffler.io")
})()

export const AppContext = (props) => {
	const { serverside } = props

	const currentLocation = serverside === true ? "" : window?.location?.pathname;

    // Left side bar global states
    const [searchBarModalOpen, setSearchBarModalOpen] = useState(false);
    const [isDocSearchModalOpen, setIsDocSearchModalOpen] = useState(false);
    const [leftSideBarOpenByClick, setLeftSideBarOpenByClick] = useState(currentLocation?.includes('/workflows/') ? false : true)
    const [windowWidth, setWindowWidth] = useState(serverside === true ? 100 : window.innerWidth);
    const [brandColor, setBrandColor] = useState(() => localStorage.getItem("brandColor") || "#ff8544");
    const [brandName, setBrandName] = useState(()=> localStorage.getItem("brandName") || "Shuffle");
    const [updateOrg, setUpdateOrg] = useState(false);

    const [themeMode, setThemeMode] = useState(() => {
      const storedTheme = localStorage.getItem("theme");
      if (!storedTheme || storedTheme === "null" || storedTheme === "undefined") {
        return "dark";
      }
      // Resolve "system" to actual theme value since MUI only accepts "light" or "dark"
      if (storedTheme === "system") {
        return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
      }
      return storedTheme;
    });
    const [supportEmail, setSupportEmail] = useState("support@shuffler.io");
    const [logoutUrl, setLogoutUrl] = useState("");

    useEffect(() => {
		if (currentLocation?.includes('/workflows/') && leftSideBarOpenByClick === true) {
			setLeftSideBarOpenByClick(false)
		}
	}, [leftSideBarOpenByClick])

    //Calculate window width
    useEffect(() => {
		if (serverside === true) {
			return
		}

        const handleResize = () => {
            setWindowWidth(window?.innerWidth);
        };

        window.addEventListener('resize', handleResize);

        return () => {
            window.removeEventListener('resize', handleResize);
        };
    }, []);

    const handleThemeChange = (theme) => {
      if (!theme || theme === "null" || theme === "undefined") {
        localStorage.setItem("theme", "dark");
        setThemeMode("dark");
        return;
      }
    
      const darkMediaQuery = window.matchMedia("(prefers-color-scheme: dark)");
    
      const applySystemTheme = () => {
        const isDark = darkMediaQuery.matches;
        setThemeMode(isDark ? "dark" : "light");
        localStorage.setItem("theme", isDark ? "dark" : "light");
      };
    
      if (theme === "system") {
        applySystemTheme();
        darkMediaQuery.addEventListener("change", applySystemTheme);
        return () => {
          darkMediaQuery.removeEventListener("change", applySystemTheme);
        };
      } else {
        setThemeMode(theme);
        localStorage.setItem("theme", theme);
      }
    };
    
    
    useEffect(() => {
      if (serverside === true) return;
    
      const theme = localStorage.getItem("theme");
    
      if (!theme || theme === "null" || theme === "undefined") {
        localStorage.setItem("theme", "dark");
        setThemeMode("dark");
        return;
      }
    
      let cleanup;
      if (theme === "system") {
        cleanup = handleThemeChange("system");
      } else {
        handleThemeChange(theme);
      }
    
      return () => {
        if (cleanup) cleanup();
      };
    }, []);

    return (
        <Context.Provider value={{
            isDocSearchModalOpen,
            setIsDocSearchModalOpen,
            searchBarModalOpen,
            setSearchBarModalOpen,
            supportEmail,
            setSupportEmail,
            logoutUrl,
            setLogoutUrl,
            leftSideBarOpenByClick,
            setLeftSideBarOpenByClick,
            windowWidth,
            themeMode,
            setThemeMode,
            handleThemeChange,
            brandColor,
            setBrandColor,
            brandName,
            setBrandName,
            updateOrg,
            setUpdateOrg,
        }}>
            {props.children}
        </Context.Provider>
    )
}
