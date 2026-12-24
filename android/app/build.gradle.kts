import java.util.Properties

plugins {
    id("com.android.application")
    kotlin("android")
}

// Keep a personal endpoint out of source control and public builds.
val localConfig = Properties().apply {
    rootProject.file("local.properties").takeIf { it.exists() }?.inputStream()?.use { load(it) }
}
val releaseKeys = localConfig.getProperty("srCode.releaseSigningDir")
    ?.takeIf { it.isNotBlank() }?.let { rootProject.file(it) }
val defaultServer = providers.gradleProperty("srCode.defaultServer")
    .getOrElse(localConfig.getProperty("srCode.defaultServer", "")).trim().trimEnd('/')
require(defaultServer.isEmpty() || defaultServer.matches(Regex("https://[a-zA-Z0-9.-]+(:[0-9]{1,5})?"))) {
    "srCode.defaultServer must be an HTTPS origin without credentials"
}

android {
    namespace = "com.srstack.srcode"
    compileSdk = 35

    defaultConfig {
        resValue("string", "default_server", defaultServer)
        applicationId = "com.srstack.srcode"
        minSdk = 26
        targetSdk = 35
        versionCode = 22
        versionName = "0.1.21"
        testInstrumentationRunner = "android.test.InstrumentationTestRunner"
    }

    signingConfigs {
        getByName("debug") {
            enableV1Signing = true
            enableV2Signing = true
        }
        releaseKeys?.let { dir ->
            create("release") {
                storeFile = dir.resolve("release.p12")
                storeType = "PKCS12"
                storePassword = dir.resolve("release.pass").readText().trimEnd()
                keyAlias = "srcode"
                keyPassword = storePassword
                enableV1Signing = true
                enableV2Signing = true
                enableV3Signing = true
                enableV4Signing = false
            }
        }
    }

    buildTypes {
        release {
            signingConfig = signingConfigs.findByName("release")
            isMinifyEnabled = false
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
        }
    }

    // All four CommonMark modules ship the same BSD license.
    packaging.resources.pickFirsts += "META-INF/LICENSE.txt"

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }
}

dependencies {
    val commonmarkVersion = "0.33.0"
    implementation("org.commonmark:commonmark:$commonmarkVersion")
    implementation("org.commonmark:commonmark-ext-gfm-tables:$commonmarkVersion")
    implementation("org.commonmark:commonmark-ext-gfm-strikethrough:$commonmarkVersion")
    implementation("org.commonmark:commonmark-ext-task-list-items:$commonmarkVersion")
    testImplementation("junit:junit:4.13.2")
}
